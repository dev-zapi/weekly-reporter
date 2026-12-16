package plans

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

type CommentPage struct {
	Comments     []chainComment `json:"comments"`
	CommentCount int            `json:"commentCount"`
}

func ListComments(ctx context.Context, q *db.Queries, itemID int64) (CommentPage, error) {
	if _, err := getItem(ctx, q, itemID); err != nil {
		return CommentPage{}, err
	}
	comments, err := listChainComments(ctx, q, itemID)
	return CommentPage{Comments: comments, CommentCount: len(comments)}, err
}

func listCommentsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}
		result, err := ListComments(r.Context(), deps.Queries, itemID)
		if err != nil {
			operationError(w, err, "Failed to fetch plan item comments", "FETCH_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, result)
	}
}

type Comment struct {
	ID         int64   `json:"id"`
	PlanItemID int64   `json:"planItemId"`
	Content    string  `json:"content"`
	Author     *string `json:"author"`
	CreatedAt  string  `json:"createdAt"`
}

func NormalizeComment(content string) (string, error) {
	if isBlankContent(content) {
		return "", invalid("Content is required and cannot be empty")
	}
	return trimJS(content), nil
}

func AddComment(ctx context.Context, tx *db.Queries, itemID int64, content string, author *string, now int64) (Comment, error) {
	if _, err := getItem(ctx, tx, itemID); err != nil {
		return Comment{}, err
	}
	content, err := NormalizeComment(content)
	if err != nil {
		return Comment{}, err
	}
	row, err := insertComment(ctx, tx, itemID, content, author, now)
	return commentFromRow(row), err
}

func commentFromRow(row db.PlanItemComment) Comment {
	return Comment{row.ID, row.PlanItemID, row.Content, row.Author, isoMillis(row.CreatedAt)}
}

func createCommentHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}
		ctx := r.Context()
		body, err := decodeJSON(r)
		if err != nil || body == nil {
			// Preserve the nested route's missing-item response even for malformed bodies.
			if _, err = getItem(ctx, deps.Queries, itemID); err == nil {
				err = errors.New("unusable request body")
			}
			operationError(w, err, "Failed to create plan item comment", "CREATE_ERROR")
			return
		}
		content, _ := asString(objectBody(body)["content"])
		author := deriveCommentAuthor(ctx, &requestHeaders{values: r.Header.Values})
		var comment Comment
		err = deps.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
			var err error
			comment, err = AddComment(ctx, tx, itemID, content, author, nowUnix())
			return err
		})
		if err != nil {
			operationError(w, err, "Failed to create plan item comment", "CREATE_ERROR")
			return
		}
		respond.JSON(w, http.StatusCreated, comment)
	}
}

// GetOwnedComment verifies the comment's original item even when a deferral
// successor includes the comment in its aggregated list.
func GetOwnedComment(ctx context.Context, q *db.Queries, itemID, commentID int64) (Comment, error) {
	if _, err := getItem(ctx, q, itemID); err != nil {
		return Comment{}, err
	}
	row, err := q.GetPlanItemComment(ctx, commentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.PlanItemID != itemID) {
		return Comment{}, commentMissing
	}
	return commentFromRow(row), err
}

func DeleteComment(ctx context.Context, tx *db.Queries, itemID, commentID int64) error {
	if _, err := GetOwnedComment(ctx, tx, itemID, commentID); err != nil {
		return err
	}
	if err := tx.DeleteCommentReferencesByCommentID(ctx, commentID); err != nil {
		return err
	}
	_, err := tx.DeletePlanItemComment(ctx, commentID)
	return err
}

func deleteCommentHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}
		commentID, ok := parseIntBase10(chi.URLParam(r, "commentId"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid comment ID"})
			return
		}
		ctx := r.Context()
		err := deps.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
			return DeleteComment(ctx, tx, itemID, commentID)
		})
		if err != nil {
			operationError(w, err, "Failed to delete plan item comment", "DELETE_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, struct {
			Deleted bool `json:"deleted"`
		}{Deleted: true})
	}
}
