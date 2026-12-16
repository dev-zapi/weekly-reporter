package prompts

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsdate"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsnum"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// StyleJSON 是 ai_styles 行的响应形状（键名与 drizzle 属性名一致）：
// temperature 列是 TEXT，所以行里是字符串；isDefault 是 boolean mode。
type StyleJSON struct {
	ID             int64   `json:"id"`
	Key            string  `json:"key"`
	Label          string  `json:"label"`
	SystemPrompt   string  `json:"systemPrompt"`
	Temperature    string  `json:"temperature"`
	DetailLevel    *string `json:"detailLevel"`
	ResultOriented *string `json:"resultOriented"`
	IsDefault      bool    `json:"isDefault"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
}

func StyleView(row db.AiStyle) StyleJSON {
	return StyleJSON{
		ID:             row.ID,
		Key:            row.Key,
		Label:          row.Label,
		SystemPrompt:   row.SystemPrompt,
		Temperature:    row.Temperature,
		DetailLevel:    row.DetailLevel,
		ResultOriented: row.ResultOriented,
		IsDefault:      row.IsDefault == 1,
		CreatedAt:      jsdate.ISOStringFromUnix(row.CreatedAt),
		UpdatedAt:      jsdate.ISOStringFromUnix(row.UpdatedAt),
	}
}

// aiStyleConfigJSON 是 rowToConfig 的结果：temperature 是 parseFloat 后的数字，
// detailLevel / resultOriented 为 null 时整个键被 JSON.stringify 丢掉。
type aiStyleConfigJSON struct {
	Label          string  `json:"label"`
	SystemPrompt   string  `json:"systemPrompt"`
	Temperature    any     `json:"temperature"`
	DetailLevel    *string `json:"detailLevel,omitempty"`
	ResultOriented *string `json:"resultOriented,omitempty"`
}

// StyleWithConfigJSON 复刻 `{ ...row, config: rowToConfig(row) }`。
type StyleWithConfigJSON struct {
	StyleJSON
	Config aiStyleConfigJSON `json:"config"`
}

func StyleWithConfigView(row db.AiStyle) StyleWithConfigJSON {
	config := aiStyleConfigJSON{
		Label:          row.Label,
		SystemPrompt:   row.SystemPrompt,
		Temperature:    temperatureValue(row.Temperature),
		DetailLevel:    row.DetailLevel,
		ResultOriented: row.ResultOriented,
	}
	return StyleWithConfigJSON{StyleJSON: StyleView(row), Config: config}
}

// temperatureValue 复刻 `parseFloat(row.temperature)` 的 JSON 输出：
// 非数值或 ±Infinity 在 JSON.stringify 里是 null。
func temperatureValue(text string) any {
	number, ok := jsnum.ParseFloat(text)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return number
}

var (
	ErrStyleKeyTaken        = errors.New("a style with this key already exists")
	ErrStyleDefaultRequired = errors.New("select another default style before clearing the current default")
	ErrLastStyle            = errors.New("无法删除最后一个风格")
	ErrDeleteDefaultStyle   = errors.New("默认风格不能删除，请先将其他风格设为默认")
)

func ListStyles(ctx context.Context, q *db.Queries) ([]db.AiStyle, error) {
	return q.ListAIStylesForPromptRoutes(ctx)
}

func GetStyleByID(ctx context.Context, q *db.Queries, id int64) (db.AiStyle, error) {
	return q.GetAIStyleForPromptRoutes(ctx, id)
}

func GetStyleByKey(ctx context.Context, q *db.Queries, key string) (db.AiStyle, error) {
	return q.GetAIStyleByKeyForAI(ctx, key)
}

type StyleWrite struct {
	After            db.AiStyle
	PreviousDefaults []db.AiStyle
	setDefault       bool
}

func PrepareStyleCreate(ctx context.Context, q *db.Queries, input StyleInput) (StyleWrite, error) {
	style := db.AiStyle{Temperature: jsnum.FormatNumber(input.Temperature)}
	return prepareStyleWrite(ctx, q, style, input)
}

func PrepareStyleUpdate(ctx context.Context, q *db.Queries, style db.AiStyle, input StyleInput) (StyleWrite, error) {
	return prepareStyleWrite(ctx, q, style, input)
}

func PrepareStyleDefault(ctx context.Context, q *db.Queries, style db.AiStyle) (StyleWrite, error) {
	return prepareStyleWrite(ctx, q, style, StyleInput{IsDefault: optionalBool{Value: true, Present: true}})
}

func prepareStyleWrite(ctx context.Context, q *db.Queries, style db.AiStyle, input StyleInput) (StyleWrite, error) {
	if input.Key.Present && input.Key.Value != style.Key {
		_, err := GetStyleByKey(ctx, q, input.Key.Value)
		switch {
		case err == nil:
			return StyleWrite{}, ErrStyleKeyTaken
		case !errors.Is(err, sql.ErrNoRows):
			return StyleWrite{}, err
		}
		style.Key = input.Key.Value
	}
	if input.Label.Present {
		style.Label = input.Label.Value
	}
	if input.SystemPrompt.Present {
		style.SystemPrompt = input.SystemPrompt.Value
	}
	if input.HasTemperature {
		style.Temperature = jsnum.FormatNumber(input.Temperature)
	}
	if input.DetailLevel.Present {
		style.DetailLevel = &input.DetailLevel.Value
	}
	if input.ResultOriented.Present {
		style.ResultOriented = &input.ResultOriented.Value
	}
	change := StyleWrite{After: style}
	if input.IsDefault.Present {
		switch {
		case input.IsDefault.Value:
			defaults, err := q.ListAIStyleDefaults(ctx)
			if err != nil {
				return StyleWrite{}, err
			}
			change.After.IsDefault = 1
			change.PreviousDefaults = defaults
			change.setDefault = true
		case style.IsDefault != 0:
			return StyleWrite{}, ErrStyleDefaultRequired
		}
	}
	return change, nil
}

// Apply writes the prepared style. Preparation and application share the caller's transaction.
func (change StyleWrite) Apply(ctx context.Context, tx *db.Queries, now time.Time) (db.AiStyle, error) {
	if change.setDefault {
		if err := tx.ClearAIStyleDefaultsForPromptRoutes(ctx, now.Unix()); err != nil {
			return db.AiStyle{}, err
		}
	}
	style := change.After
	if style.ID == 0 {
		return tx.InsertAIStyleForPromptRoutes(ctx, db.InsertAIStyleForPromptRoutesParams{
			Key: style.Key, Label: style.Label, SystemPrompt: style.SystemPrompt, Temperature: style.Temperature,
			DetailLevel: style.DetailLevel, ResultOriented: style.ResultOriented,
			IsDefault: style.IsDefault, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
		})
	}
	return tx.UpdateAIStyleForPromptRoutes(ctx, db.UpdateAIStyleForPromptRoutesParams{
		Key: &style.Key, Label: &style.Label, SystemPrompt: &style.SystemPrompt, Temperature: &style.Temperature,
		DetailLevel: style.DetailLevel, ResultOriented: style.ResultOriented,
		IsDefault: &style.IsDefault, ID: style.ID, UpdatedAt: now.Unix(),
	})
}

type StyleDelete struct {
	Style     db.AiStyle
	Templates []db.ListStyleDeleteTemplatesRow
	Reports   []db.ListStyleDeleteReportsRow
}

func PrepareStyleDelete(ctx context.Context, q *db.Queries, style db.AiStyle) (StyleDelete, error) {
	count, err := q.CountAIStylesForPromptRoutes(ctx)
	if err != nil {
		return StyleDelete{}, err
	}
	if count <= 1 {
		return StyleDelete{}, ErrLastStyle
	}
	if style.IsDefault != 0 {
		return StyleDelete{}, ErrDeleteDefaultStyle
	}
	templates, err := q.ListStyleDeleteTemplates(ctx, style.Key)
	if err != nil {
		return StyleDelete{}, err
	}
	reports, err := q.ListStyleDeleteReports(ctx, &style.Key)
	if err != nil {
		return StyleDelete{}, err
	}
	return StyleDelete{Style: style, Templates: templates, Reports: reports}, nil
}

func (change StyleDelete) Apply(ctx context.Context, tx *db.Queries, now time.Time) error {
	if err := tx.ClearReportStyleOverrideForPromptRoutes(ctx, &change.Style.Key); err != nil {
		return err
	}
	if err := tx.ResetTemplateStyleForPromptRoutes(ctx, db.ResetTemplateStyleForPromptRoutesParams{
		UpdatedAt: now.Unix(), AiStyle: change.Style.Key,
	}); err != nil {
		return err
	}
	return tx.DeleteAIStyleForPromptRoutes(ctx, change.Style.ID)
}
