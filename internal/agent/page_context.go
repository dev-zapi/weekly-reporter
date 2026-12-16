package agent

import (
	"encoding/json"
	"errors"
	"time"
)

// PageContext identifies the resources visible when this turn was submitted.
// It is a hint for choosing reads, and does not grant permission to write.
type PageContext struct {
	Page      string `json:"page"`
	StartDate string `json:"startDate,omitempty"`
	EndDate   string `json:"endDate,omitempty"`
	EventID   int64  `json:"eventId,omitempty"`
	Scope     string `json:"scope,omitempty"`
	ItemID    int64  `json:"itemId,omitempty"`
	ReportID  int64  `json:"reportId,omitempty"`
	Audience  string `json:"audience,omitempty"`
}

var ErrInvalidPageContext = errors.New("Provide valid Agent page and resource hints.")

func (p *PageContext) validate() error {
	if p == nil {
		return nil
	}
	if p.StartDate != "" || p.EndDate != "" {
		start, startErr := time.Parse(time.DateOnly, p.StartDate)
		end, endErr := time.Parse(time.DateOnly, p.EndDate)
		if startErr != nil || endErr != nil || start.After(end) {
			return ErrInvalidPageContext
		}
	}
	if p.EventID < 0 || p.ItemID < 0 || p.ReportID < 0 {
		return ErrInvalidPageContext
	}
	switch p.Page {
	case "timeline":
		if p.Scope == "" && p.ItemID == 0 && p.ReportID == 0 && p.Audience == "" {
			return nil
		}
	case "plans":
		if (p.Scope == "week" || p.Scope == "month") && p.StartDate != "" && p.EventID == 0 && p.ReportID == 0 && p.Audience == "" {
			return nil
		}
	case "reports":
		if (p.Audience == "" || p.Audience == "leadership" || p.Audience == "personal") && p.EventID == 0 && p.Scope == "" && p.ItemID == 0 {
			return nil
		}
	}
	return ErrInvalidPageContext
}

func samePageContext(a, b *PageContext) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func encodePageContext(page *PageContext) *string {
	if page == nil {
		return nil
	}
	// PageContext contains only string and integer fields.
	raw, _ := json.Marshal(page)
	return ptr(string(raw))
}

const taskInstructions = `Help the user with timeline evidence, period plans, and weekly reports. Resolve the current task before selecting tools.
The explicit target in the current user message takes precedence. Use current page hints to disambiguate when the user leaves the target implicit. Consider the recent conversation and ongoing task, especially in the Agent workspace or when the message explicitly continues a previous task. Page hints apply only to this turn. They identify what the user was viewing and do not establish facts or authorize changes.
For a request like “帮我补一下昨天” on Timeline, start by checking yesterday’s recorded events with events.list and relativeRange yesterday. On Plans, inspect the selected plan item with plans.get or the visible period with plans.list. On Reports, read the report with reports.get for the specific report and audience, or locate the right report and audience if unspecified. Then identify where yesterday’s progress belongs. Use the browser timezone for relative dates. A date visible on the page does not override an explicit date in the user’s message.
In a blank session without page hints, use read-only queries when they can clarify the task. If the intended destination or the facts to write are still ambiguous, ask a focused question about the missing destination or facts before invoking a write tool. Follow the usual confirmation rules for the resolved operation.`
