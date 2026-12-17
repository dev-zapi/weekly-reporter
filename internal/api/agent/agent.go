package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	systemagent "github.com/dev-zapi/weekly-reporter/internal/agent"
	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/engine"
)

func Mount(r chi.Router, queries *db.Queries, provider engine.ProviderFactory, legacyGeneration bool) {
	h := handlers{service: systemagent.New(queries, provider)}
	r.Group(func(r chi.Router) {
		r.Use(workspaceAuth)
		r.Get("/agent/reports/{reportID}/sources/{audience}", h.listFinalSources)
		r.Get("/agent/reports/{reportID}/sources/{audience}/legacy/{proposalID}", h.legacyFinalSource)
		if legacyGeneration {
			return
		}
		r.Get("/agent/skills", h.skills)
		r.Get("/agent/sessions", h.list)
		r.Get("/agent/sessions/{sessionID}/proposals/{proposalID}", h.reviewProposal)
		r.Post("/agent/sessions/{sessionID}/proposals/{proposalID}/accept", h.acceptProposal)
		r.Post("/agent/sessions/{sessionID}/proposals/{proposalID}/reject", h.rejectProposal)
		r.Post("/agent/sessions", h.create)
		r.Get("/agent/sessions/{sessionID}", h.history)
		r.Patch("/agent/sessions/{sessionID}", h.updateSession)
		r.Delete("/agent/sessions/{sessionID}", h.deleteSession)
		r.Post("/agent/sessions/{sessionID}/turns", h.submit)
		r.Get("/agent/sessions/{sessionID}/turns/{turnID}", h.turn)
		r.Post("/agent/sessions/{sessionID}/turns/{turnID}/stop", h.stop)
		r.Post("/agent/sessions/{sessionID}/write-receipts/{receiptID}/undo", h.undoWriteReceipt)
		r.Get("/agent/sessions/{sessionID}/pending-changes", h.listChanges)
		r.Get("/agent/sessions/{sessionID}/pending-changes/{changeID}", h.getChange)
		r.Post("/agent/sessions/{sessionID}/pending-changes/confirm", h.confirmChanges)
		r.Post("/agent/sessions/{sessionID}/pending-changes/discard", h.discardChanges)
		r.Post("/agent/sessions/{sessionID}/pending-changes/{changeID}/discard", h.discardChange)
	})
}

type handlers struct {
	service *systemagent.Service
}

func workspaceAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, ok := auth.ResultFromContext(r.Context())
		if !ok {
			respond.Error(w, http.StatusUnauthorized, "Unauthorized", "UNAUTHORIZED")
			return
		}
		if identity.Mode == auth.ModePAT {
			respond.Error(w, http.StatusForbidden, "Agent sessions are available in the workspace.", "AGENT_WORKSPACE_REQUIRED")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h handlers) skills(w http.ResponseWriter, _ *http.Request) {
	respond.JSON(w, http.StatusOK, systemagent.Skills())
}

func (h handlers) list(w http.ResponseWriter, r *http.Request) {
	before, ok := beforeCursor(w, r)
	if !ok {
		return
	}
	archived := false
	if value := r.URL.Query().Get("archived"); value != "" {
		var err error
		archived, err = strconv.ParseBool(value)
		if err != nil {
			respond.Error(w, http.StatusBadRequest, "Invalid archived filter.", "INVALID_AGENT_INPUT")
			return
		}
	}
	page, err := h.service.Sessions(r.Context(), before, archived)
	writeJSON(w, http.StatusOK, page, err)
}

func (h handlers) create(w http.ResponseWriter, r *http.Request) {
	session, err := h.service.CreateSession(r.Context())
	writeJSON(w, http.StatusCreated, session, err)
}

func (h handlers) updateSession(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	var edit systemagent.SessionEdit
	if !decodeRequest(w, r, 4_000, &edit) {
		respond.Error(w, http.StatusBadRequest, "Invalid Agent session update.", "INVALID_AGENT_INPUT")
		return
	}
	session, err := h.service.UpdateSession(r.Context(), sessionID, edit)
	writeJSON(w, http.StatusOK, session, err)
}

func (h handlers) deleteSession(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	if err := h.service.DeleteSession(r.Context(), sessionID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handlers) history(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	before, ok := beforeCursor(w, r)
	if !ok {
		return
	}
	history, err := h.service.History(r.Context(), sessionID, before)
	writeJSON(w, http.StatusOK, history, err)
}

func (h handlers) submit(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	var submission systemagent.Submission
	if !decodeRequest(w, r, 96_000, &submission) {
		respond.Error(w, http.StatusBadRequest, "Invalid Agent turn request.", "INVALID_AGENT_INPUT")
		return
	}
	prepared, err := h.service.PrepareTurn(r.Context(), sessionID, submission)
	if err != nil {
		writeError(w, err)
		return
	}
	if prepared.Replay {
		respond.JSON(w, http.StatusOK, prepared.Turn)
		return
	}

	h.service.RunTurn(prepared, turnStream(w))
}

func turnStream(w http.ResponseWriter) func(systemagent.StreamEvent) error {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	stream := json.NewEncoder(w)
	stream.SetEscapeHTML(false)
	controller := http.NewResponseController(w)
	return func(event systemagent.StreamEvent) error {
		if err := stream.Encode(event); err != nil {
			return err
		}
		return controller.Flush()
	}
}

func (h handlers) turn(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	turnID, ok := pathID(w, r, "turnID")
	if !ok {
		return
	}
	turn, err := h.service.Turn(r.Context(), sessionID, turnID)
	writeJSON(w, http.StatusOK, turn, err)
}

func (h handlers) stop(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	turnID, ok := pathID(w, r, "turnID")
	if !ok {
		return
	}
	turn, err := h.service.Stop(r.Context(), sessionID, turnID)
	writeJSON(w, http.StatusOK, turn, err)
}

func (h handlers) undoWriteReceipt(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	receiptID, ok := pathID(w, r, "receiptID")
	if !ok {
		return
	}
	receipt, err := h.service.UndoWriteReceipt(r.Context(), sessionID, receiptID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respond.Error(w, http.StatusNotFound, "Agent write receipt not found.", "AGENT_NOT_FOUND")
	case errors.Is(err, systemagent.ErrUndoConflict), errors.Is(err, events.ErrEventReferenced):
		respond.Error(w, http.StatusConflict, err.Error(), "AGENT_UNDO_CONFLICT")
	default:
		writeJSON(w, http.StatusOK, receipt, err)
	}
}

func pathID(w http.ResponseWriter, r *http.Request, parameter string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, parameter), 10, 64)
	if err != nil || id < 1 {
		respond.Error(w, http.StatusNotFound, "Agent session or turn not found.", "AGENT_NOT_FOUND")
		return 0, false
	}
	return id, true
}

func beforeCursor(w http.ResponseWriter, r *http.Request) (int64, bool) {
	value := r.URL.Query().Get("before")
	if value == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 {
		respond.Error(w, http.StatusBadRequest, "Invalid Agent history cursor.", "INVALID_AGENT_CURSOR")
		return 0, false
	}
	return id, true
}

func decodeRequest(w http.ResponseWriter, r *http.Request, limit int64, out any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	return decoder.Decode(out) == nil && errors.Is(decoder.Decode(new(any)), io.EOF)
}

func writeJSON(w http.ResponseWriter, status int, data any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	respond.JSON(w, status, data)
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respond.Error(w, http.StatusNotFound, "Agent session or turn not found.", "AGENT_NOT_FOUND")
	case errors.Is(err, systemagent.ErrSubmissionConflict), errors.Is(err, systemagent.ErrConflict), errors.Is(err, systemagent.ErrArchivedSession), errors.Is(err, systemagent.ErrAdoptedSession):
		respond.Error(w, http.StatusConflict, err.Error(), "AGENT_CONFLICT")
	case errors.Is(err, systemagent.ErrInvalidInput), errors.Is(err, systemagent.ErrInvalidPageContext), errors.Is(err, systemagent.ErrInvalidSessionEdit), errors.Is(err, systemagent.ErrInvalidSkill):
		respond.Error(w, http.StatusBadRequest, err.Error(), "INVALID_AGENT_INPUT")
	case errors.Is(err, systemagent.ErrModelMissing):
		respond.Error(w, http.StatusConflict, err.Error(), "AGENT_MODEL_REQUIRED")
	default:
		log.Printf("Agent API failed: %v", err)
		respond.Error(w, http.StatusInternalServerError, "Could not load or save the Agent session.", "AGENT_ERROR")
	}
}
