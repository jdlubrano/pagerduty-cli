package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const pagerDutyAPIBaseURL = "https://api.pagerduty.com"

type Reference struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Summary string `json:"summary"`
	HTMLURL string `json:"html_url"`
}

type Assignment struct {
	At       string    `json:"at"`
	Assignee Reference `json:"assignee"`
}

type Priority struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type IncidentBody struct {
	Type    string `json:"type"`
	Details string `json:"details"`
}

type Incident struct {
	ID                 string       `json:"id"`
	IncidentNumber     uint         `json:"incident_number"`
	Title              string       `json:"title"`
	Description        string       `json:"description"`
	Status             string       `json:"status"`
	Urgency            string       `json:"urgency"`
	CreatedAt          string       `json:"created_at"`
	LastStatusChangeAt string       `json:"last_status_change_at"`
	HTMLURL            string       `json:"html_url"`
	Service            Reference    `json:"service"`
	EscalationPolicy   Reference    `json:"escalation_policy"`
	Assignments        []Assignment `json:"assignments"`
	Priority           *Priority    `json:"priority"`
	Body               IncidentBody `json:"body"`
}

type Note struct {
	ID        string    `json:"id"`
	User      Reference `json:"user"`
	Content   string    `json:"content"`
	CreatedAt string    `json:"created_at"`
}

type User struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Email   string `json:"email"`
	HTMLURL string `json:"html_url"`
}

type incidentListResponse struct {
	Incidents []Incident `json:"incidents"`
	Limit     int        `json:"limit"`
	Offset    int        `json:"offset"`
	More      bool       `json:"more"`
	Total     int        `json:"total"`
}

type pdClient struct {
	token   string
	baseURL string
	http    *http.Client
}

func newPDClient(token string) *pdClient {
	return &pdClient{
		token:   token,
		baseURL: pagerDutyAPIBaseURL,
		http:    &http.Client{Timeout: 20 * time.Second},
	}
}

func (c *pdClient) ListIncidents(statuses []string, limit, offset int) (*incidentListResponse, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	query := url.Values{}
	query.Set("limit", strconv.Itoa(limit))
	query.Set("offset", strconv.Itoa(offset))
	query.Set("sort_by", "created_at:desc")
	for _, status := range statuses {
		if status != "" {
			query.Add("statuses[]", status)
		}
	}

	var result incidentListResponse
	if err := c.request(http.MethodGet, "/incidents?"+query.Encode(), nil, "", &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *pdClient) ListNotes(id string) ([]Note, error) {
	var result struct {
		Notes []Note `json:"notes"`
	}
	if err := c.request(http.MethodGet, "/incidents/"+url.PathEscape(id)+"/notes", nil, "", &result); err != nil {
		return nil, err
	}
	return result.Notes, nil
}

func (c *pdClient) AddNote(id, from, content string) (*Note, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("note cannot be empty")
	}
	payload := map[string]interface{}{
		"note": map[string]string{"content": content},
	}
	var result struct {
		Note Note `json:"note"`
	}
	if err := c.request(http.MethodPost, "/incidents/"+url.PathEscape(id)+"/notes", payload, from, &result); err != nil {
		return nil, err
	}
	return &result.Note, nil
}

func (c *pdClient) AddStatusUpdate(id, from, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return fmt.Errorf("status update cannot be empty")
	}
	return c.request(
		http.MethodPost,
		"/incidents/"+url.PathEscape(id)+"/status_updates",
		map[string]string{"message": message},
		from,
		nil,
	)
}

func (c *pdClient) Acknowledge(id, from string) error {
	return c.manage(id, from, map[string]interface{}{"status": "acknowledged"})
}

func (c *pdClient) Resolve(id, from string) error {
	return c.manage(id, from, map[string]interface{}{"status": "resolved"})
}

func (c *pdClient) SetUrgency(id, from, urgency string) error {
	if urgency != "high" && urgency != "low" {
		return fmt.Errorf("urgency must be high or low")
	}
	return c.manage(id, from, map[string]interface{}{"urgency": urgency})
}

func (c *pdClient) Escalate(id, from string, level int) error {
	if level < 1 {
		return fmt.Errorf("escalation level must be at least 1")
	}
	return c.manage(id, from, map[string]interface{}{"escalation_level": level})
}

func (c *pdClient) Assign(id, from, userID string) error {
	if strings.TrimSpace(userID) == "" {
		return fmt.Errorf("user ID cannot be empty")
	}
	return c.manage(id, from, map[string]interface{}{
		"assignments": []map[string]interface{}{
			{"assignee": map[string]string{"id": userID, "type": "user_reference"}},
		},
	})
}

func (c *pdClient) Snooze(id, from string, durationSeconds int) error {
	if durationSeconds <= 0 {
		return fmt.Errorf("snooze duration must be greater than zero")
	}
	return c.request(
		http.MethodPost,
		"/incidents/"+url.PathEscape(id)+"/snooze",
		map[string]int{"duration": durationSeconds},
		from,
		nil,
	)
}

func (c *pdClient) ListUsers(queryText string) ([]User, error) {
	query := url.Values{}
	query.Set("limit", "100")
	if strings.TrimSpace(queryText) != "" {
		query.Set("query", strings.TrimSpace(queryText))
	}
	var result struct {
		Users []User `json:"users"`
	}
	if err := c.request(http.MethodGet, "/users?"+query.Encode(), nil, "", &result); err != nil {
		return nil, err
	}
	return result.Users, nil
}

func (c *pdClient) manage(id, from string, changes map[string]interface{}) error {
	incident := map[string]interface{}{
		"id":   id,
		"type": "incident",
	}
	for key, value := range changes {
		incident[key] = value
	}
	payload := map[string]interface{}{
		"incidents": []interface{}{incident},
	}
	return c.request(http.MethodPut, "/incidents", payload, from, nil)
}

func (c *pdClient) request(method, path string, payload interface{}, from string, target interface{}) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}

	req, err := http.NewRequest(method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Token token="+c.token)
	req.Header.Set("Accept", "application/vnd.pagerduty+json;version=2")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "pagerduty-cli-tui")
	if strings.TrimSpace(from) != "" {
		req.Header.Set("From", strings.TrimSpace(from))
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parsePagerDutyError(resp.StatusCode, responseBody)
	}
	if target == nil || len(responseBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(responseBody, target); err != nil {
		return fmt.Errorf("decode PagerDuty response: %w", err)
	}
	return nil
}

func parsePagerDutyError(status int, body []byte) error {
	var payload struct {
		Error struct {
			Message string   `json:"message"`
			Errors  []string `json:"errors"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err == nil && payload.Error.Message != "" {
		if len(payload.Error.Errors) > 0 {
			return fmt.Errorf("PagerDuty API %d: %s (%s)", status, payload.Error.Message, strings.Join(payload.Error.Errors, "; "))
		}
		return fmt.Errorf("PagerDuty API %d: %s", status, payload.Error.Message)
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		text = http.StatusText(status)
	}
	return fmt.Errorf("PagerDuty API %d: %s", status, text)
}
