package templates

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsdate"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsparse"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/officialtemplates"
)

var ErrValidation = errors.New("invalid template fields")
var errNullTemplate = errors.New("template body is null")

// TemplateJSON 是 templates 行的响应形状：键名与 drizzle 的属性名一致
// （camelCase），时间列是 Date 经 JSON.stringify 得到的 ISO 字符串。
type TemplateJSON struct {
	ID               int64   `json:"id"`
	Name             string  `json:"name"`
	Content          string  `json:"content"`
	Description      *string `json:"description"`
	Tags             *string `json:"tags"`
	SourceTemplateID *string `json:"sourceTemplateId"`
	AiStyle          string  `json:"aiStyle"`
	CreatedAt        string  `json:"createdAt"`
	UpdatedAt        string  `json:"updatedAt"`
}

func TemplateView(row db.Template) TemplateJSON {
	return TemplateJSON{
		ID:               row.ID,
		Name:             row.Name,
		Content:          row.Content,
		Description:      row.Description,
		Tags:             row.Tags,
		SourceTemplateID: row.SourceTemplateID,
		AiStyle:          row.AiStyle,
		CreatedAt:        jsdate.ISOStringFromUnix(row.CreatedAt),
		UpdatedAt:        jsdate.ISOStringFromUnix(row.UpdatedAt),
	}
}

type TemplateList struct {
	Official []officialtemplates.OfficialTemplate `json:"official"`
	User     []TemplateJSON                       `json:"user"`
}

func List(ctx context.Context, q *db.Queries, origin string) (TemplateList, error) {
	result := TemplateList{Official: []officialtemplates.OfficialTemplate{}, User: []TemplateJSON{}}
	if origin != "user" {
		result.Official = officialtemplates.All
	}
	if origin != "official" {
		rows, err := q.ListTemplatesForTemplateRoutes(ctx)
		if err != nil {
			return TemplateList{}, err
		}
		for _, row := range rows {
			result.User = append(result.User, TemplateView(row))
		}
	}
	return result, nil
}

func GetUser(ctx context.Context, q *db.Queries, id string) (db.Template, error) {
	n, ok := jsparse.ParseInt(id)
	if !ok {
		return db.Template{}, sql.ErrNoRows
	}
	return q.GetTemplateForTemplateRoutes(ctx, n)
}

func PrepareCreate(body any) (db.Template, error) {
	input, ok := parseTemplateBody(body)
	if !ok {
		return db.Template{}, ErrValidation
	}
	draft := db.Template{Name: input.Name, Content: input.Content, AiStyle: "formal"}
	return applyFields(draft, input), nil
}

func PrepareUpdate(template db.Template, body any) (db.Template, error) {
	if body == nil {
		return db.Template{}, errNullTemplate
	}
	if isStyleOnlyUpdate(body) {
		style, ok := parseStyleOnlyBody(body)
		if !ok {
			return db.Template{}, ErrValidation
		}
		if style.Present {
			template.AiStyle = style.Value
		}
		return template, nil
	}
	input, ok := parseTemplateBody(body)
	if !ok {
		return db.Template{}, ErrValidation
	}
	return applyFields(template, input), nil
}

func applyFields(template db.Template, input templateInput) db.Template {
	template.Name = input.Name
	template.Content = input.Content
	if input.Description.Present {
		template.Description = &input.Description.Value
	}
	if input.Tags.Present {
		template.Tags = &input.Tags.Value
	}
	if input.AiStyle.Present {
		template.AiStyle = input.AiStyle.Value
	}
	return template
}

// PrepareClone returns the draft and the source snapshot used to compute it.
func PrepareClone(ctx context.Context, q *db.Queries, body any) (db.Template, any, error) {
	input, ok := parseCloneBody(body)
	if !ok {
		return db.Template{}, nil, ErrValidation
	}
	var draft db.Template
	var source any
	switch {
	case strings.HasPrefix(input.SourceID, "official-"):
		official, ok := officialtemplates.ByID(input.SourceID)
		if !ok {
			return db.Template{}, nil, sql.ErrNoRows
		}
		draft.Name, draft.Content, draft.AiStyle = official.Name, official.Content, official.AiStyle
		source = official
	case strings.HasPrefix(input.SourceID, "user-"):
		user, err := GetUser(ctx, q, strings.TrimPrefix(input.SourceID, "user-"))
		if err != nil {
			return db.Template{}, nil, err
		}
		draft.Name, draft.Content, draft.AiStyle = user.Name, user.Content, user.AiStyle
		source = user
	default:
		return db.Template{}, nil, sql.ErrNoRows
	}
	if input.Name.Present {
		draft.Name = input.Name.Value
	}
	if input.Content.Present && input.Content.Value != "" {
		draft.Content = input.Content.Value
	}
	draft.SourceTemplateID = &input.SourceID
	return draft, source, nil
}

func Insert(ctx context.Context, q *db.Queries, draft db.Template, now time.Time) (db.Template, error) {
	return q.InsertTemplateForTemplateRoutes(ctx, db.InsertTemplateForTemplateRoutesParams{
		Name: draft.Name, Content: draft.Content, Description: draft.Description, Tags: draft.Tags,
		AiStyle: draft.AiStyle, SourceTemplateID: draft.SourceTemplateID, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
	})
}

func Update(ctx context.Context, q *db.Queries, draft db.Template, now time.Time) (db.Template, error) {
	return q.UpdateTemplateForTemplateRoutes(ctx, db.UpdateTemplateForTemplateRoutesParams{
		ID: draft.ID, Name: draft.Name, Content: draft.Content, Description: draft.Description, Tags: draft.Tags,
		AiStyle: draft.AiStyle, UpdatedAt: now.Unix(),
	})
}

func Delete(ctx context.Context, q *db.Queries, id int64) error {
	return q.DeleteTemplateForTemplateRoutes(ctx, id)
}
