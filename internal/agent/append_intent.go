package agent

import (
	"regexp"
	"strings"
)

var appendIntent = map[string]*regexp.Regexp{
	eventCreateOperation:     appendCommand(`(?:record|log)\b|(?:add|create|save|capture)\s+(?:(?:a|an|the|this|new|manual|timeline)\s+)*(?:event|entry)\b`, `(?:补记|補記|记下|記下|记录|記錄|新增(?:一条)?(?:事件|时间线))`),
	planCreateOperation:      appendCommand(`schedule\b[^\n.!?;]*\b(?:in|on|into)\s+(?:the\s+)?plan\b|(?:add|create|insert|put)\s+(?:(?:a|the|this|new|plan|weekly|monthly)\s+)*(?:item|task)\b|(?:add|insert|put)\b[^\n.!?;]*\b(?:to|into|in)\s+(?:the\s+)?(?:weekly\s+|monthly\s+)?plan\b`, `(?:安排|列入|加到|添加|新增)[^\n。！？；]*(?:计划|計劃|計畫|条目|條目|任务|任務)`),
	planCommentAddOperation:  appendCommand(`(?:append|add|post|record|leave)\b[^\n.!?;]*\b(?:note|comment|plan item)\b|comment\s+on\b`, `(?:追加|添加|新增|写|寫|留)[^\n。！？；]*(?:评论|評論|备注|備註)`),
	annotationReplyOperation: appendCommand(`(?:reply|respond|answer)\s+(?:to|on|in)\s+(?:(?:the|this|leadership|personal|report)\s+)*(?:annotations?\b|A[1-9][0-9]*\b)|(?:add|append|post|send|write)\s+(?:(?:a|the|this|new|ordinary)\s+)*reply\b`, `(?:回复|回覆|答复|返信)`),
	reportCreateOperation:    appendCommand(`(?:create|add|start|make)\s+(?:(?:a|the|this|new|weekly)\s+)*report\b`, `(?:新建|创建|建立|生成)[^\n。！？；]*(?:周报|週報|報告|报告)`),
}

func appendCommand(english, chinese string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[.!?;。！？；\n]\s*|,\s*(?:then|and)\s+)(?:(?:please|then)\s+|(?:could|can|would|will)\s+you\s+)*(?:` +
		english + `)|(?:^|[，。！？；\n])\s*(?:(?:请|請|帮我|幫我|麻烦|麻煩|把)[ \t]*)*(?:` + chinese + `)`)
}

var (
	createNamedReport = regexp.MustCompile(`(?i)^\s*(?:please\s+)?create\s+["“]?`)
	declinedAppend    = regexp.MustCompile(`(?i)\b(?:do not|don't|never|without|avoid|don't actually)\s+(?:\w+\s+)?(?:record|log|capture|add|create|save|schedule|plan|append|post|leave|write|reply|respond|answer)\b|(?:别|別|不要|无需|無需|不用|不需要|先不)(?:帮我|幫我)?(?:写|寫|记录|記錄|补记|補記|新增|追加|回复|回覆|创建|建立|安排)`)
	quotedAppendText  = regexp.MustCompile("(?m)^>[^\n]*|\x60\x60\x60[\\s\\S]*?\x60\x60\x60|\x60[^\x60\n]*\x60|\"[^\"\n]*\"|“[^”\n]*”|‘[^’\n]*’|(?:^|[[:space:]])'[^'\n]*'")
)

// Recognize a request in the user's own message. Ambiguous wording leaves
// the change for review. Tool reasons and read results provide no consent.
func appendRequested(message, operation string) bool {
	message = strings.TrimSpace(quotedAppendText.ReplaceAllString(message, " "))
	request := appendIntent[operation]
	return request != nil && !declinedAppend.MatchString(message) && request.MatchString(message)
}

func reportAppendRequested(message, title string) bool {
	if appendRequested(message, reportCreateOperation) {
		return true
	}
	// The user may directly ask to create the named report without the word "report".
	prefix := createNamedReport.FindStringIndex(message)
	if prefix == nil || declinedAppend.MatchString(message) {
		return false
	}
	rest := strings.TrimSpace(message[prefix[1]:])
	rest, found := strings.CutPrefix(rest, title)
	return found && (rest == "" || strings.ContainsRune(" \t\n.!?:,\"”", []rune(rest)[0]))
}

func appendRequiresReview(operation string, requested bool, evidence *ChangeEvidence, argumentsFromUser bool) bool {
	return registeredOperations[operation].policy != ordinaryAppend || !requested || (evidence != nil && !argumentsFromUser)
}
