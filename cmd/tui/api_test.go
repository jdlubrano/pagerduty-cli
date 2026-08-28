package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func testClient(server *httptest.Server) *pdClient {
	client := newPDClient("test-token")
	client.baseURL = server.URL
	client.http = server.Client()
	return client
}

func TestListIncidentsIncludesRepeatedStatuses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Token token=test-token" {
			t.Fatalf("unexpected Authorization header: %q", got)
		}
		statuses := r.URL.Query()["statuses[]"]
		if len(statuses) != 2 || statuses[0] != "triggered" || statuses[1] != "acknowledged" {
			t.Fatalf("unexpected statuses query: %#v", statuses)
		}
		if got := r.URL.Query().Get("sort_by"); got != "created_at:desc" {
			t.Fatalf("unexpected sort_by: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"incidents":[],"limit":100,"offset":0,"more":false}`))
	}))
	defer server.Close()

	client := testClient(server)
	if _, err := client.ListIncidents([]string{"triggered", "acknowledged"}, 100, 0); err != nil {
		t.Fatal(err)
	}
}

func TestAddNoteUsesFromHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("unexpected method: %s", r.Method)
		}
		if got := r.Header.Get("From"); got != "operator@example.com" {
			t.Fatalf("unexpected From header: %q", got)
		}
		var body map[string]map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if got := body["note"]["content"]; got != "investigating database latency" {
			t.Fatalf("unexpected note content: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"note":{"id":"N1","content":"investigating database latency"}}`))
	}))
	defer server.Close()

	client := testClient(server)
	if _, err := client.AddNote("P123", "operator@example.com", "investigating database latency"); err != nil {
		t.Fatal(err)
	}
}

func TestAcknowledgeUsesManageIncidentsPayload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/incidents" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("From"); got != "operator@example.com" {
			t.Fatalf("unexpected From header: %q", got)
		}
		var body struct {
			Incidents []struct {
				ID     string `json:"id"`
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"incidents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Incidents) != 1 || body.Incidents[0].ID != "P123" || body.Incidents[0].Type != "incident" || body.Incidents[0].Status != "acknowledged" {
			t.Fatalf("unexpected payload: %#v", body.Incidents)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"incidents":[]}`))
	}))
	defer server.Close()

	client := testClient(server)
	if err := client.Acknowledge("P123", "operator@example.com"); err != nil {
		t.Fatal(err)
	}
}
