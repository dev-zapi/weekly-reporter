package prompts

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

func GetGeneratePrompt(ctx context.Context, q *db.Queries) (string, error) {
	row, err := q.GetSystemPromptForPromptRoutes(ctx, "generate")
	if errors.Is(err, sql.ErrNoRows) {
		return builtinGeneratePrompt, nil
	}
	return row.PromptText, err
}

const builtinGeneratePrompt = `你是周报终版生成助手。请严格依据原稿中的事实，按照模板要求输出 Markdown 周报。

规则：
- 只处理当前受众版本提供的原稿，不得引入其他版本的信息。
- 可以重组、合并、概括和补全表达，但不得虚构项目、数字、结果、时间或计划。
- 模板是格式规范，不要输出模板占位符、解释文字或代码围栏。
- 原稿没有事实支撑的章节请省略，或明确写出暂无内容。
- 只返回终版 Markdown 正文。`
