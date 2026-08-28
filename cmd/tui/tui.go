package tui

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/jdlubrano/pagerduty-cli/config"
	"github.com/rivo/tview"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type incidentFilter struct {
	Name     string
	Statuses []string
}

type model struct {
	app       *tview.Application
	pages     *tview.Pages
	table     *tview.Table
	details   *tview.TextView
	notes     *tview.TextView
	status    *tview.TextView
	header    *tview.TextView
	client    *pdClient
	fromEmail string

	incidents []Incident
	filter    incidentFilter
	modalOpen bool
}

var filters = map[rune]incidentFilter{
	'1': {Name: "open", Statuses: []string{"triggered", "acknowledged"}},
	'2': {Name: "triggered", Statuses: []string{"triggered"}},
	'3': {Name: "acknowledged", Statuses: []string{"acknowledged"}},
	'4': {Name: "resolved", Statuses: []string{"resolved"}},
	'5': {Name: "all", Statuses: nil},
}

func NewTUICmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Open an interactive PagerDuty incident console",
		Long:  "Open a Linux terminal UI for viewing and managing PagerDuty incidents, notes, assignments, escalation, urgency, and snoozes.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if configuredAPIToken() == "" {
				return fmt.Errorf("PagerDuty API token is missing; set api-token in ~/.pagerduty.yml or PAGERDUTY_API_TOKEN")
			}
			return run()
		},
	}
	return cmd
}

func run() error {
	m := &model{
		app:       tview.NewApplication(),
		client:    newPDClient(configuredAPIToken()),
		fromEmail: configuredUserEmail(),
		filter:    filters['1'],
	}
	m.buildUI()
	m.refreshIncidents()
	return m.app.SetRoot(m.pages, true).EnableMouse(true).Run()
}

func (m *model) buildUI() {
	m.header = tview.NewTextView().
		SetDynamicColors(true).
		SetTextAlign(tview.AlignLeft)
	m.header.SetBorderPadding(0, 0, 1, 1)

	m.table = tview.NewTable().
		SetSelectable(true, false).
		SetFixed(1, 0).
		SetBorders(false)
	m.table.SetBorder(true).SetTitle(" Incidents ")
	m.table.SetSelectionChangedFunc(func(row, column int) {
		if row <= 0 || row-1 >= len(m.incidents) {
			return
		}
		m.renderDetails(m.incidents[row-1])
		m.loadNotes(m.incidents[row-1].ID)
	})
	m.table.SetSelectedFunc(func(row, column int) {
		if row > 0 {
			m.app.SetFocus(m.details)
		}
	})

	m.details = tview.NewTextView().
		SetDynamicColors(true).
		SetWrap(true).
		SetWordWrap(true).
		SetScrollable(true)
	m.details.SetBorder(true).SetTitle(" Incident details ")

	m.notes = tview.NewTextView().
		SetDynamicColors(true).
		SetWrap(true).
		SetWordWrap(true).
		SetScrollable(true)
	m.notes.SetBorder(true).SetTitle(" Notes / comments ")

	m.status = tview.NewTextView().SetDynamicColors(true)
	m.status.SetBorderPadding(0, 0, 1, 1)

	right := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(m.details, 0, 3, false).
		AddItem(m.notes, 0, 2, false)

	body := tview.NewFlex().
		AddItem(m.table, 0, 3, true).
		AddItem(right, 0, 2, false)

	root := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(m.header, 2, 0, false).
		AddItem(body, 0, 1, true).
		AddItem(m.status, 2, 0, false)

	m.pages = tview.NewPages().AddPage("main", root, true, true)
	m.renderHeader()
	m.setStatus("r refresh  1 open  2 triggered  3 ack  4 resolved  5 all  Enter details  ? help  q quit")

	m.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if m.modalOpen {
			return event
		}

		if event.Key() == tcell.KeyEsc {
			m.app.SetFocus(m.table)
			return nil
		}
		if event.Key() != tcell.KeyRune {
			return event
		}

		switch event.Rune() {
		case 'q':
			m.app.Stop()
			return nil
		case 'r':
			m.refreshIncidents()
			return nil
		case '?':
			m.showHelp()
			return nil
		case 'a':
			m.acknowledgeSelected()
			return nil
		case 'x':
			m.resolveSelected()
			return nil
		case 'n':
			m.noteSelected()
			return nil
		case 'p':
			m.statusUpdateSelected()
			return nil
		case 'g':
			m.assignSelected()
			return nil
		case 'e':
			m.escalateSelected()
			return nil
		case 's':
			m.snoozeSelected()
			return nil
		case 'u':
			m.toggleUrgencySelected()
			return nil
		case 'o':
			m.openSelected()
			return nil
		}

		if filter, ok := filters[event.Rune()]; ok {
			m.filter = filter
			m.renderHeader()
			m.refreshIncidents()
			return nil
		}
		return event
	})
}

func (m *model) renderHeader() {
	writeMode := "[green]write enabled[-]"
	if strings.TrimSpace(m.fromEmail) == "" {
		writeMode = "[yellow]read-only until user-email is configured[-]"
	}
	m.header.SetText(fmt.Sprintf("[::b]PagerDuty Incident Console[::-]   filter: [aqua]%s[-]   %s", tview.Escape(m.filter.Name), writeMode))
}

func (m *model) refreshIncidents() {
	m.setStatus("[aqua]Refreshing incidents...[-]")
	filter := m.filter
	go func() {
		result, err := m.client.ListIncidents(filter.Statuses, 100, 0)
		m.app.QueueUpdateDraw(func() {
			if err != nil {
				m.setStatus("[red]Refresh failed: " + tview.Escape(err.Error()) + "[-]")
				return
			}
			m.incidents = result.Incidents
			m.renderIncidentTable()
			more := ""
			if result.More {
				more = " (showing first 100)"
			}
			m.setStatus(fmt.Sprintf("[green]Loaded %d incident(s)%s.[-]  r refresh  ? help  q quit", len(result.Incidents), more))
		})
	}()
}

func (m *model) renderIncidentTable() {
	m.table.Clear()
	headers := []string{"#", "Status", "Urgency", "Service", "Title", "Age"}
	for column, header := range headers {
		m.table.SetCell(0, column, tview.NewTableCell("[::b]"+header+"[::-]").
			SetSelectable(false).
			SetExpansion(boolToInt(column == 4)))
	}

	for row, incident := range m.incidents {
		statusText, statusColor := styleStatus(incident.Status)
		urgency := incident.Urgency
		if urgency == "high" {
			urgency = "[red]high[-]"
		}
		m.table.SetCell(row+1, 0, tview.NewTableCell(fmt.Sprintf("%d", incident.IncidentNumber)).SetTextColor(tcell.ColorGray))
		m.table.SetCell(row+1, 1, tview.NewTableCell(statusText).SetTextColor(statusColor))
		m.table.SetCell(row+1, 2, tview.NewTableCell(urgency))
		m.table.SetCell(row+1, 3, tview.NewTableCell(incident.Service.Summary))
		m.table.SetCell(row+1, 4, tview.NewTableCell(incident.Title).SetExpansion(1))
		m.table.SetCell(row+1, 5, tview.NewTableCell(relativeAge(incident.CreatedAt)).SetTextColor(tcell.ColorGray))
	}

	if len(m.incidents) == 0 {
		m.details.SetText("No incidents match the current filter.")
		m.notes.SetText("")
		return
	}
	m.table.Select(1, 0)
	m.renderDetails(m.incidents[0])
	m.loadNotes(m.incidents[0].ID)
}

func (m *model) renderDetails(incident Incident) {
	assignees := make([]string, 0, len(incident.Assignments))
	for _, assignment := range incident.Assignments {
		if assignment.Assignee.Summary != "" {
			assignees = append(assignees, assignment.Assignee.Summary)
		}
	}
	if len(assignees) == 0 {
		assignees = append(assignees, "unassigned")
	}

	priority := "-"
	if incident.Priority != nil && incident.Priority.Name != "" {
		priority = incident.Priority.Name
	}

	details := incident.Body.Details
	if details == "" {
		details = incident.Description
	}
	if details == "" {
		details = "-"
	}

	status, _ := styleStatus(incident.Status)
	text := fmt.Sprintf(
		"[::b]#%d  %s[::-]\n\nStatus: %s\nUrgency: %s\nPriority: %s\nService: %s\nAssigned: %s\nEscalation policy: %s\nCreated: %s\nLast change: %s\n\n[::b]Details[::-]\n%s\n\n[gray]ID: %s[-]",
		incident.IncidentNumber,
		tview.Escape(incident.Title),
		status,
		tview.Escape(incident.Urgency),
		tview.Escape(priority),
		tview.Escape(incident.Service.Summary),
		tview.Escape(strings.Join(assignees, ", ")),
		tview.Escape(incident.EscalationPolicy.Summary),
		tview.Escape(formatTime(incident.CreatedAt)),
		tview.Escape(formatTime(incident.LastStatusChangeAt)),
		tview.Escape(details),
		tview.Escape(incident.ID),
	)
	m.details.SetText(text)
}

func (m *model) loadNotes(incidentID string) {
	if incidentID == "" {
		return
	}
	m.notes.SetText("[gray]Loading notes...[-]")
	go func(id string) {
		notes, err := m.client.ListNotes(id)
		m.app.QueueUpdateDraw(func() {
			current, ok := m.selectedIncident()
			if !ok || current.ID != id {
				return
			}
			if err != nil {
				m.notes.SetText("[red]Could not load notes: " + tview.Escape(err.Error()) + "[-]")
				return
			}
			m.renderNotes(notes)
		})
	}(incidentID)
}

func (m *model) renderNotes(notes []Note) {
	if len(notes) == 0 {
		m.notes.SetText("[gray]No notes yet. Press n to add one.[-]")
		return
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].CreatedAt > notes[j].CreatedAt })
	var b strings.Builder
	for _, note := range notes {
		author := note.User.Summary
		if author == "" {
			author = "PagerDuty user"
		}
		fmt.Fprintf(&b, "[aqua]%s[-] [gray]%s[-]\n%s\n\n", tview.Escape(author), tview.Escape(formatTime(note.CreatedAt)), tview.Escape(note.Content))
	}
	m.notes.SetText(strings.TrimSpace(b.String()))
}

func (m *model) acknowledgeSelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	if incident.Status == "acknowledged" {
		m.setStatus("[yellow]Incident is already acknowledged.[-]")
		return
	}
	m.runWriteAction("Acknowledging incident", func() error {
		return m.client.Acknowledge(incident.ID, m.fromEmail)
	})
}

func (m *model) resolveSelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	m.confirm("Resolve incident", fmt.Sprintf("Resolve #%d?", incident.IncidentNumber), func() {
		m.runWriteAction("Resolving incident", func() error {
			return m.client.Resolve(incident.ID, m.fromEmail)
		})
	})
}

func (m *model) noteSelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	m.prompt("Add note / comment", "Note", "", func(value string) {
		m.runWriteAction("Adding note", func() error {
			_, err := m.client.AddNote(incident.ID, m.fromEmail, value)
			return err
		})
	})
}

func (m *model) statusUpdateSelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	m.prompt("Send status update", "Message", "", func(value string) {
		m.runWriteAction("Sending status update", func() error {
			return m.client.AddStatusUpdate(incident.ID, m.fromEmail, value)
		})
	})
}

func (m *model) assignSelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	m.prompt("Find PagerDuty user", "Name/email", "", func(query string) {
		m.setStatus("[aqua]Searching users...[-]")
		go func() {
			users, err := m.client.ListUsers(query)
			m.app.QueueUpdateDraw(func() {
				if err != nil {
					m.setStatus("[red]User search failed: " + tview.Escape(err.Error()) + "[-]")
					return
				}
				m.showUserPicker(incident, users)
			})
		}()
	})
}

func (m *model) showUserPicker(incident Incident, users []User) {
	if len(users) == 0 {
		m.setStatus("[yellow]No users matched that search.[-]")
		return
	}

	list := tview.NewList().ShowSecondaryText(true)
	list.SetBorder(true).SetTitle(" Assign incident ")
	for _, user := range users {
		user := user
		name := user.Name
		if name == "" {
			name = user.Summary
		}
		list.AddItem(name, user.Email, 0, func() {
			m.closeModal()
			m.runWriteAction("Assigning incident", func() error {
				return m.client.Assign(incident.ID, m.fromEmail, user.ID)
			})
		})
	}
	list.SetDoneFunc(func() { m.closeModal() })
	list.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEsc {
			m.closeModal()
			return nil
		}
		return event
	})
	m.openModal("users", centered(list, 80, 22), list)
}

func (m *model) escalateSelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	m.prompt("Escalate incident", "Escalation level", "2", func(value string) {
		level, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || level < 1 {
			m.setStatus("[red]Escalation level must be a positive number.[-]")
			return
		}
		m.runWriteAction("Escalating incident", func() error {
			return m.client.Escalate(incident.ID, m.fromEmail, level)
		})
	})
}

func (m *model) snoozeSelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	m.prompt("Snooze incident", "Minutes", "30", func(value string) {
		minutes, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || minutes <= 0 {
			m.setStatus("[red]Snooze minutes must be a positive number.[-]")
			return
		}
		m.runWriteAction("Snoozing incident", func() error {
			return m.client.Snooze(incident.ID, m.fromEmail, minutes*60)
		})
	})
}

func (m *model) toggleUrgencySelected() {
	incident, ok := m.selectedIncident()
	if !ok {
		return
	}
	urgency := "high"
	if incident.Urgency == "high" {
		urgency = "low"
	}
	m.runWriteAction("Changing urgency to "+urgency, func() error {
		return m.client.SetUrgency(incident.ID, m.fromEmail, urgency)
	})
}

func (m *model) openSelected() {
	incident, ok := m.selectedIncident()
	if !ok || incident.HTMLURL == "" {
		m.setStatus("[yellow]No PagerDuty web URL is available for this incident.[-]")
		return
	}
	if err := exec.Command("xdg-open", incident.HTMLURL).Start(); err != nil {
		m.setStatus("[red]Could not open browser: " + tview.Escape(err.Error()) + "[-]")
		return
	}
	m.setStatus("[green]Opened incident in your browser.[-]")
}

func (m *model) runWriteAction(label string, action func() error) {
	if strings.TrimSpace(m.fromEmail) == "" {
		m.showMessage("Write action unavailable", "Set user-email in ~/.pagerduty.yml or export PAGERDUTY_USER_EMAIL. PagerDuty requires the acting user's email for incident write actions.")
		return
	}
	m.setStatus("[aqua]" + tview.Escape(label) + "...[-]")
	go func() {
		err := action()
		m.app.QueueUpdateDraw(func() {
			if err != nil {
				m.setStatus("[red]" + tview.Escape(label) + " failed: " + tview.Escape(err.Error()) + "[-]")
				return
			}
			m.setStatus("[green]" + tview.Escape(label) + " succeeded.[-]")
			m.refreshIncidents()
		})
	}()
}

func (m *model) selectedIncident() (Incident, bool) {
	row, _ := m.table.GetSelection()
	if row <= 0 || row-1 >= len(m.incidents) {
		return Incident{}, false
	}
	return m.incidents[row-1], true
}

func (m *model) showHelp() {
	help := `Keyboard shortcuts

Navigation
  ↑/↓ or j/k   Move through incidents
  Enter        Focus incident details
  Esc          Return to incident list
  r            Refresh
  1            Open (triggered + acknowledged)
  2            Triggered only
  3            Acknowledged only
  4            Resolved only
  5            All statuses (first 100)

Incident actions
  a            Acknowledge
  x            Resolve (asks for confirmation)
  n            Add note / comment
  p            Send status update
  g            Reassign to a PagerDuty user
  e            Escalate to a selected level
  s            Snooze for N minutes
  u            Toggle urgency high/low
  o            Open incident in PagerDuty web UI

General
  ?            This help
  q            Quit

Write actions require user-email in ~/.pagerduty.yml or PAGERDUTY_USER_EMAIL.`
	modal := tview.NewModal().SetText(help).AddButtons([]string{"Close"})
	modal.SetDoneFunc(func(buttonIndex int, buttonLabel string) { m.closeModal() })
	m.openModal("help", centered(modal, 72, 32), modal)
}

func (m *model) showMessage(title, message string) {
	modal := tview.NewModal().SetText(message).AddButtons([]string{"OK"})
	modal.SetTitle(" " + title + " ").SetBorder(true)
	modal.SetDoneFunc(func(buttonIndex int, buttonLabel string) { m.closeModal() })
	m.openModal("message", centered(modal, 72, 12), modal)
}

func (m *model) confirm(title, message string, yes func()) {
	modal := tview.NewModal().SetText(message).AddButtons([]string{"Cancel", "Yes"})
	modal.SetTitle(" " + title + " ").SetBorder(true)
	modal.SetDoneFunc(func(buttonIndex int, buttonLabel string) {
		m.closeModal()
		if buttonLabel == "Yes" {
			yes()
		}
	})
	m.openModal("confirm", centered(modal, 60, 9), modal)
}

func (m *model) prompt(title, label, initial string, done func(string)) {
	input := tview.NewInputField().SetLabel(label + ": ").SetText(initial).SetFieldWidth(50)
	form := tview.NewForm().
		AddFormItem(input).
		AddButton("Submit", func() {
			value := input.GetText()
			m.closeModal()
			done(value)
		}).
		AddButton("Cancel", func() { m.closeModal() })
	form.SetBorder(true).SetTitle(" " + title + " ")
	form.SetCancelFunc(func() { m.closeModal() })
	m.openModal("prompt", centered(form, 72, 11), form)
}

func (m *model) openModal(name string, primitive tview.Primitive, focus tview.Primitive) {
	m.modalOpen = true
	m.pages.AddPage("modal", primitive, true, true)
	m.app.SetFocus(focus)
}

func (m *model) closeModal() {
	m.pages.RemovePage("modal")
	m.modalOpen = false
	m.app.SetFocus(m.table)
}

func (m *model) setStatus(text string) {
	m.status.SetText(text)
}

func centered(p tview.Primitive, width, height int) tview.Primitive {
	return tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(p, height, 0, true).
			AddItem(nil, 0, 1, false), width, 0, true).
		AddItem(nil, 0, 1, false)
}

func styleStatus(status string) (string, tcell.Color) {
	switch status {
	case "triggered":
		return "triggered", tcell.ColorRed
	case "acknowledged":
		return "acknowledged", tcell.ColorYellow
	case "resolved":
		return "resolved", tcell.ColorGreen
	default:
		return status, tcell.ColorWhite
	}
}

func formatTime(value string) string {
	if value == "" {
		return "-"
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	return t.Local().Format("2006-01-02 15:04:05 MST")
}

func relativeAge(value string) string {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return "-"
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return "<1m"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func configuredAPIToken() string {
	if value := strings.TrimSpace(os.Getenv("PAGERDUTY_API_TOKEN")); value != "" {
		return value
	}
	return strings.TrimSpace(config.GetApiToken())
}

func configuredUserEmail() string {
	if value := strings.TrimSpace(os.Getenv("PAGERDUTY_USER_EMAIL")); value != "" {
		return value
	}
	// If the API token came from ~/.pagerduty.yml, config.GetApiToken() has
	// already loaded that file into Viper, so user-email is available here.
	return strings.TrimSpace(viper.GetString("user-email"))
}
