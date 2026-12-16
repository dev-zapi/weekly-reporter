package reports

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
)

func mountAnnotationRoutes(r chi.Router, deps Deps) {
	service := reportannotations.Service{Queries: deps.Queries}
	prefix := "/reports/{id}/variants/{variant}/annotations"
	r.Post(prefix+"/preview-impact", previewFinalImpactHandler(deps))
	r.Get(prefix, func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := annotationReportID(w, r)
		if !ok {
			return
		}
		status := r.URL.Query().Get("status")
		if status == "" {
			status = "open"
		}
		if status != "open" && status != "resolved" {
			respond.Error(w, http.StatusBadRequest, "Annotation status must be open or resolved", "INVALID_INPUT")
			return
		}
		result, err := service.List(r.Context(), reportID, chi.URLParam(r, "variant"), status)
		writeAnnotationResponse(w, http.StatusOK, result, err)
	})
	r.Post(prefix, func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := annotationReportID(w, r)
		if !ok {
			return
		}
		author, ok := annotationAuthor(w, r)
		if !ok {
			return
		}
		var request struct {
			Body   string                   `json:"body"`
			Anchor reportannotations.Target `json:"anchor"`
		}
		if !decodeAnnotationBody(w, r, &request) {
			return
		}
		result, err := service.Create(r.Context(), reportID, chi.URLParam(r, "variant"), request.Body, request.Anchor, author)
		writeAnnotationResponse(w, http.StatusCreated, result, err)
	})
	detail := prefix + "/{number}"
	r.Get(detail, withAnnotationScope(func(w http.ResponseWriter, r *http.Request, scope annotationScope) {
		result, err := service.Get(r.Context(), scope.reportID, scope.audience, scope.number)
		writeAnnotationResponse(w, http.StatusOK, result, err)
	}))
	r.Post(detail+"/replies", withAnnotationScope(func(w http.ResponseWriter, r *http.Request, scope annotationScope) {
		author, ok := annotationAuthor(w, r)
		if !ok {
			return
		}
		var request struct {
			Body string `json:"body"`
		}
		if !decodeAnnotationBody(w, r, &request) {
			return
		}
		result, err := service.Reply(r.Context(), scope.reportID, scope.audience, scope.number, request.Body, author)
		writeAnnotationResponse(w, http.StatusCreated, result, err)
	}))
	r.Post(detail+"/resolve", withAnnotationScope(annotationStatusHandler(service.Resolve)))
	r.Post(detail+"/reopen", withAnnotationScope(annotationStatusHandler(service.Reopen)))
	r.Post(detail+"/re-anchor", withAnnotationScope(func(w http.ResponseWriter, r *http.Request, scope annotationScope) {
		author, ok := annotationAuthor(w, r)
		if !ok {
			return
		}
		var request struct {
			ExpectedRevision      int64                     `json:"expectedRevision"`
			ExpectedFinalRevision *int64                    `json:"expectedFinalRevision"`
			Anchor                *reportannotations.Target `json:"anchor"`
			Resolve               bool                      `json:"resolve"`
			Reply                 *string                   `json:"reply"`
		}
		if !decodeAnnotationBody(w, r, &request) {
			return
		}
		action := reportannotations.ReanchorAction
		if request.Resolve {
			action = reportannotations.ResolveAndReanchorAction
		}
		result, err := service.Reanchor(r.Context(), scope.reportID, scope.audience, scope.number, request.ExpectedFinalRevision, reportannotations.Handling{
			ExpectedRevision: request.ExpectedRevision, Anchor: request.Anchor, Action: action, Reply: request.Reply,
		}, author)
		writeAnnotationResponse(w, http.StatusOK, result, err)
	}))
	r.Delete(detail+"/replies/{replyId}", withAnnotationScope(func(w http.ResponseWriter, r *http.Request, scope annotationScope) {
		value := chi.URLParam(r, "replyId")
		replyID, err := strconv.ParseInt(value, 10, 64)
		if err != nil || replyID <= 0 || value != strconv.FormatInt(replyID, 10) {
			respond.Error(w, http.StatusBadRequest, "Invalid annotation reply ID", "INVALID_ID")
			return
		}
		var request annotationRevisionRequest
		if !decodeAnnotationBody(w, r, &request) {
			return
		}
		result, err := service.DeleteReply(r.Context(), scope.reportID, scope.audience, scope.number, replyID, request.ExpectedRevision)
		writeAnnotationResponse(w, http.StatusOK, result, err)
	}))
	r.Delete(detail, withAnnotationScope(func(w http.ResponseWriter, r *http.Request, scope annotationScope) {
		var request annotationRevisionRequest
		if !decodeAnnotationBody(w, r, &request) {
			return
		}
		result, err := service.Delete(r.Context(), scope.reportID, scope.audience, scope.number, request.ExpectedRevision)
		writeAnnotationResponse(w, http.StatusOK, result, err)
	}))
}

type annotationScope struct {
	reportID int64
	audience string
	number   int64
}

type annotationHandler func(http.ResponseWriter, *http.Request, annotationScope)

type annotationRevisionRequest struct {
	ExpectedRevision int64 `json:"expectedRevision"`
}

func annotationStatusHandler(changeStatus func(context.Context, int64, string, int64, int64, reportannotations.Author) (reportannotations.Annotation, error)) annotationHandler {
	return func(w http.ResponseWriter, r *http.Request, scope annotationScope) {
		author, ok := annotationAuthor(w, r)
		if !ok {
			return
		}
		var request annotationRevisionRequest
		if !decodeAnnotationBody(w, r, &request) {
			return
		}
		result, err := changeStatus(r.Context(), scope.reportID, scope.audience, scope.number, request.ExpectedRevision, author)
		writeAnnotationResponse(w, http.StatusOK, result, err)
	}
}

func withAnnotationScope(handler annotationHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := annotationReportID(w, r)
		if !ok {
			return
		}
		value := chi.URLParam(r, "number")
		number, err := strconv.ParseInt(strings.TrimPrefix(value, "A"), 10, 64)
		if err != nil || number <= 0 || value != reportannotations.FormatNumber(number) {
			respond.Error(w, http.StatusBadRequest, "Invalid annotation number", "INVALID_ID")
			return
		}
		handler(w, r, annotationScope{reportID, chi.URLParam(r, "variant"), number})
	}
}

func annotationAuthor(w http.ResponseWriter, r *http.Request) (reportannotations.Author, bool) {
	identity, ok := auth.ResultFromContext(r.Context())
	if !ok {
		respond.Error(w, http.StatusUnauthorized, "Unauthorized", "")
		return reportannotations.Author{}, false
	}
	author := reportannotations.Author{Kind: "user"}
	if identity.Mode == auth.ModePAT {
		author.Kind = "external-agent"
		author.Name = strings.Join(r.Header.Values("X-Weekly-Reporter-Agent"), ", ")
		if author.Name == "" && identity.PATName != nil {
			author.Name = *identity.PATName
		}
	}
	return author, true
}

func decodeAnnotationBody(w http.ResponseWriter, r *http.Request, request any) bool {
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(request); err != nil || decoder.Decode(new(any)) != io.EOF {
		respond.Error(w, http.StatusBadRequest, "Invalid annotation body", "INVALID_INPUT")
		return false
	}
	return true
}

func annotationReportID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	reportID, ok := parseReportID(r)
	if !ok {
		respond.Error(w, http.StatusBadRequest, "Invalid report ID", "INVALID_ID")
	}
	return reportID, ok
}

func writeAnnotationResponse(w http.ResponseWriter, status int, result any, err error) {
	switch {
	case err == nil:
		respond.JSON(w, status, result)
	case errors.Is(err, reportannotations.ErrInvalidAudience), errors.Is(err, reportannotations.ErrEmptyBody),
		errors.Is(err, reportannotations.ErrEmptyReply), errors.Is(err, reportannotations.ErrInvalidRevision),
		errors.Is(err, reportannotations.ErrInvalidHandling), errors.Is(err, reportannotations.ErrInvalidFinalRevision):
		respond.Error(w, http.StatusBadRequest, err.Error(), "INVALID_INPUT")
	case errors.Is(err, reportannotations.ErrInvalidAnchor):
		respond.Error(w, http.StatusBadRequest, err.Error(), "INVALID_ANCHOR")
	case errors.Is(err, reportannotations.ErrAnchorConflict), errors.Is(err, reportannotations.ErrAmbiguousAnchor):
		respond.Error(w, http.StatusConflict, err.Error(), "ANCHOR_CONFLICT")
	case errors.Is(err, reportannotations.ErrFinalRevisionConflict):
		respond.Error(w, http.StatusConflict, err.Error(), "FINAL_REVISION_CONFLICT")
	case errors.Is(err, reportannotations.ErrRevisionConflict):
		respond.Error(w, http.StatusConflict, err.Error(), "REVISION_CONFLICT")
	case errors.Is(err, reportannotations.ErrStatusConflict), errors.Is(err, reportannotations.ErrSystemEntry):
		respond.Error(w, http.StatusConflict, err.Error(), "ANNOTATION_CONFLICT")
	case errors.Is(err, reportannotations.ErrMissingFinal), errors.Is(err, reportannotations.ErrMissingAnnotation), errors.Is(err, reportannotations.ErrMissingReply):
		respond.Error(w, http.StatusNotFound, err.Error(), "NOT_FOUND")
	default:
		log.Printf("report annotations: %v", err)
		respond.Error(w, http.StatusInternalServerError, "Failed to access report annotations", "ANNOTATION_ERROR")
	}
}
