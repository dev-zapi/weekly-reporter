package reports

import (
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
	r.Get(prefix+"/{number}", func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := annotationReportID(w, r)
		if !ok {
			return
		}
		value := chi.URLParam(r, "number")
		number, err := strconv.ParseInt(strings.TrimPrefix(value, "A"), 10, 64)
		if err != nil || number <= 0 || value != "A"+strconv.FormatInt(number, 10) {
			respond.Error(w, http.StatusBadRequest, "Invalid annotation number", "INVALID_ID")
			return
		}
		result, err := service.Get(r.Context(), reportID, chi.URLParam(r, "variant"), number)
		writeAnnotationResponse(w, http.StatusOK, result, err)
	})
	r.Post(prefix, func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := annotationReportID(w, r)
		if !ok {
			return
		}
		identity, ok := auth.ResultFromContext(r.Context())
		if !ok {
			respond.Error(w, http.StatusUnauthorized, "Unauthorized", "")
			return
		}
		var request struct {
			Body   string                   `json:"body"`
			Anchor reportannotations.Target `json:"anchor"`
		}
		decoder := json.NewDecoder(r.Body)
		if err := decoder.Decode(&request); err != nil || decoder.Decode(new(any)) != io.EOF {
			respond.Error(w, http.StatusBadRequest, "Invalid annotation body", "INVALID_INPUT")
			return
		}

		author := reportannotations.Author{Kind: "user"}
		if identity.Mode == auth.ModePAT {
			author.Kind = "external-agent"
			author.Name = strings.Join(r.Header.Values("X-Weekly-Reporter-Agent"), ", ")
			if author.Name == "" && identity.PATName != nil {
				author.Name = *identity.PATName
			}
		}
		result, err := service.Create(r.Context(), reportID, chi.URLParam(r, "variant"), request.Body, request.Anchor, author)
		writeAnnotationResponse(w, http.StatusCreated, result, err)
	})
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
	case errors.Is(err, reportannotations.ErrInvalidAudience), errors.Is(err, reportannotations.ErrEmptyBody):
		respond.Error(w, http.StatusBadRequest, err.Error(), "INVALID_INPUT")
	case errors.Is(err, reportannotations.ErrInvalidAnchor):
		respond.Error(w, http.StatusBadRequest, err.Error(), "INVALID_ANCHOR")
	case errors.Is(err, reportannotations.ErrAnchorConflict), errors.Is(err, reportannotations.ErrAmbiguousAnchor):
		respond.Error(w, http.StatusConflict, err.Error(), "ANCHOR_CONFLICT")
	case errors.Is(err, reportannotations.ErrMissingFinal), errors.Is(err, reportannotations.ErrMissingAnnotation):
		respond.Error(w, http.StatusNotFound, err.Error(), "NOT_FOUND")
	default:
		log.Printf("report annotations: %v", err)
		respond.Error(w, http.StatusInternalServerError, "Failed to access report annotations", "ANNOTATION_ERROR")
	}
}
