package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

const (
	timelinePlanReview  = "timeline-plan-review"
	weeklyReportWriting = "weekly-report-writing"
	skillSource         = "application"
)

const skillInstructions = `Use skills.load for a timeline review against period plans or to write a final report. Use domain tools directly for focused requests and ad hoc scheduling. Continue a prior workflow with skills.load and its resumeTurnId when the user requests it. Ask which turn to resume if ambiguous. Continue from saved receipts.`

//go:embed skills/timeline-plan-review.md
var timelinePlanInstructions string

//go:embed skills/weekly-report-writing.md
var weeklyReportInstructions string

type SkillMetadata struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	UseWhen     string `json:"useWhen"`
	Version     string `json:"version"`
	Source      string `json:"source"`
}

type SkillUse struct {
	SkillMetadata
	Instructions   string `json:"instructions,omitempty"`
	Mode           string `json:"mode"`
	ToolCallID     string `json:"toolCallId,omitempty"`
	ResumeTurnID   int64  `json:"resumeTurnId,omitempty"`
	WorkflowTurnID int64  `json:"workflowTurnId,omitempty"`
	ResumeSequence int64  `json:"resumeSequence,omitempty"`
}

type skillSelection struct {
	RequestedSkillID string    `json:"requestedSkillId,omitempty"`
	ResumeTurnID     int64     `json:"resumeTurnId,omitempty"`
	Use              *SkillUse `json:"use,omitempty"`
}

type builtInSkill struct {
	SkillMetadata
	localName    string
	instructions string
}

var builtInSkills = []builtInSkill{
	{
		SkillMetadata: SkillMetadata{
			ID: timelinePlanReview, Name: "Timeline and plan review",
			Description: "Compare recorded work with period plans and discuss follow-up.",
			UseWhen:     "Review work in a date range against the corresponding period plans.",
		},
		localName: "时间线与计划核对", instructions: timelinePlanInstructions,
	},
	{
		SkillMetadata: SkillMetadata{
			ID: weeklyReportWriting, Name: "Weekly report writing",
			Description: "Draft a final from the selected report and audience's writing materials.",
			UseWhen:     "Draft or revise a weekly report final, including requested annotation handling.",
		},
		localName: "周报写作", instructions: weeklyReportInstructions,
	},
}

var (
	ErrInvalidSkill = errors.New("Select an available built-in skill or a turn to continue in this session.")
	skillsTool      = aiclient.Tool{
		Name:        "skills",
		Description: "List available built-in skills or load one for this turn. For an explicit continuation of a prior skill workflow, use resumeTurnId to restore its original version and receipts.",
		Parameters: json.RawMessage(`{
		  "type":"object","required":["operation","params"],"additionalProperties":false,
		  "properties":{
		    "operation":{"type":"string","enum":["list","load"]},
		    "params":{"type":"object","additionalProperties":false,"properties":{
		      "id":{"type":"string","enum":["timeline-plan-review","weekly-report-writing"]},
		      "resumeTurnId":{"type":"integer","minimum":1}
		    }}
		  }
		}`),
	}
)

func (skill builtInSkill) metadata() SkillMetadata {
	metadata := skill.SkillMetadata
	metadata.Version = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(skill.instructions)))
	metadata.Source = skillSource
	return metadata
}

func Skills() []SkillMetadata {
	skills := make([]SkillMetadata, 0, len(builtInSkills))
	for _, skill := range builtInSkills {
		skills = append(skills, skill.metadata())
	}
	return skills
}

func findSkill(id string) *SkillUse {
	for _, skill := range builtInSkills {
		if skill.ID == id {
			return &SkillUse{SkillMetadata: skill.metadata(), Instructions: skill.instructions}
		}
	}
	return nil
}

func namedSkill(message string) string {
	// Only explicit invocations select a skill before the first model request.
	// The model can recognize requests phrased without the skill's name.
	first, _, _ := strings.Cut(message, "\n")
	text := strings.ToLower(strings.TrimSpace(first))
	for _, courtesy := range []string{"please ", "could you ", "can you ", "would you "} {
		text = strings.TrimPrefix(text, courtesy)
	}
	for _, prefix := range []string{"use the ", "use ", "load the ", "load ", "$", "请使用", "请加载", "请用", "使用", "加载", "用"} {
		if strings.HasPrefix(text, prefix) {
			text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
			break
		}
	}
	text = strings.TrimLeft(text, "`\"“‘「『【")
	for _, skill := range builtInSkills {
		for _, name := range []string{skill.ID, strings.ToLower(skill.Name), skill.localName} {
			rest, found := strings.CutPrefix(text, name)
			if !found {
				continue
			}
			if name == skill.localName || rest == "" || strings.ContainsRune(" :.,!?：，。！？`\"”’」』】", []rune(rest)[0]) {
				return skill.ID
			}
		}
	}
	return ""
}

func prepareSkillSelection(ctx context.Context, tx *db.Queries, sessionID int64, submission Submission) (skillSelection, error) {
	selection := skillSelection{RequestedSkillID: submission.SkillID, ResumeTurnID: submission.ResumeTurnID}
	if submission.ResumeTurnID != 0 {
		skill, err := restoreSkill(ctx, tx, sessionID, submission.ResumeTurnID, 0)
		selection.Use = skill
		return selection, err
	}
	id := submission.SkillID
	if id == "" {
		id = namedSkill(submission.Message)
	}
	if id == "" {
		return selection, nil
	}
	selection.Use = findSkill(id)
	if selection.Use == nil {
		return skillSelection{}, ErrInvalidSkill
	}
	selection.Use.Mode = "selected"
	return selection, nil
}

func restoreSkill(ctx context.Context, queries *db.Queries, sessionID, originID, currentID int64) (*SkillUse, error) {
	if originID < 1 || (currentID > 0 && originID >= currentID) {
		return nil, ErrInvalidSkill
	}
	row, err := queries.GetAgentTurn(ctx, db.GetAgentTurnParams{SessionID: sessionID, ID: originID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidSkill
	}
	if err != nil {
		return nil, err
	}
	origin, err := turnFromRow(row)
	if err != nil {
		return nil, err
	}
	if origin.Status == "running" || origin.Skill == nil {
		return nil, ErrInvalidSkill
	}
	skill := *origin.Skill
	skill.Mode, skill.ToolCallID, skill.ResumeTurnID, skill.ResumeSequence = "resumed", "", originID, origin.Sequence
	if skill.WorkflowTurnID == 0 {
		skill.WorkflowTurnID = originID
	}
	return &skill, nil
}

func (s *Service) runSkillTool(ctx context.Context, sessionID int64, turn *Turn, record *ToolRecord) error {
	var input toolInput
	var params struct {
		ID           string `json:"id"`
		ResumeTurnID int64  `json:"resumeTurnId"`
	}
	if decodeObject(record.Input, &input) != nil || input.Reason != "" ||
		!strings.HasPrefix(strings.TrimSpace(string(input.Params)), "{") ||
		decodeObject(string(input.Params), &params) != nil {
		record.Error = "Provide a skills operation and a params object."
		return nil
	}
	switch input.Operation {
	case "list":
		if params.ID == "" && params.ResumeTurnID == 0 {
			return setSkillReceipt(record, "skills.list", Skills())
		}
	case "load":
		if (params.ID != "") == (params.ResumeTurnID != 0) {
			break
		}
		if turn.Skill != nil {
			if turn.Skill.ID == params.ID || (params.ResumeTurnID > 0 && turn.Skill.ResumeTurnID == params.ResumeTurnID) {
				return setSkillReceipt(record, "skills.load", skillReceipt(turn.Skill))
			}
			record.Error = "A skill is already active. Start a new turn to select another workflow."
			return nil
		}
		skill := findSkill(params.ID)
		if params.ResumeTurnID != 0 {
			var err error
			skill, err = restoreSkill(ctx, s.queries, sessionID, params.ResumeTurnID, turn.ID)
			if err != nil && !errors.Is(err, ErrInvalidSkill) {
				return err
			}
		} else if skill != nil {
			skill.Mode = "loaded"
		}
		if skill != nil {
			skill.ToolCallID = record.ID
			record.Skill, turn.Skill = skill, skill
			return setSkillReceipt(record, "skills.load", skillReceipt(skill))
		}
	}
	record.Error, record.ErrorCode = "Use skills.list with empty params or skills.load with a valid id or resumeTurnId.", "INVALID_SKILL"
	return nil
}

func skillReceipt(skill *SkillUse) SkillUse {
	receipt := *skill
	receipt.Instructions = ""
	return receipt
}

func setSkillReceipt(record *ToolRecord, operation string, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	record.Receipt = &ReadReceipt{Operation: operation, Source: "Built-in skills", Result: raw}
	return nil
}

func withSkill(system string, skill *SkillUse) string {
	if skill == nil {
		return system
	}
	return system + "\n\nActive built-in skill: " + skill.Name + " (" + skill.ID + ", " + skill.Version + ")\n" + skill.Instructions
}
