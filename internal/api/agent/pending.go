package agent

import (
	"errors"
	"net/http"

	systemagent "github.com/dev-zapi/weekly-reporter/internal/agent"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
)

func (h handlers) listChanges(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	before, ok := beforeCursor(w, r)
	if !ok {
		return
	}
	page, err := h.service.PendingChanges(r.Context(), sessionID, before, r.URL.Query().Get("status"))
	writePendingJSON(w, page, err)
}

func (h handlers) getChange(w http.ResponseWriter, r *http.Request) {
	sessionID, sessionOK := pathID(w, r, "sessionID")
	if !sessionOK {
		return
	}
	id, ok := pathID(w, r, "changeID")
	if !ok {
		return
	}
	change, err := h.service.PendingChange(r.Context(), sessionID, id)
	writePendingJSON(w, change, err)
}

func (h handlers) confirmChanges(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	var request struct {
		Changes     []systemagent.PendingSelection `json:"changes"`
		RetryTurnID int64                          `json:"retryTurnId,omitempty"`
	}
	if !decodeRequest(w, r, 8000, &request) {
		writePendingJSON(w, nil, systemagent.ErrInvalidPendingSelection)
		return
	}
	if len(request.Changes) == 1 && request.Changes[0].ID > 0 && request.Changes[0].ExpectedVersion != "" && request.RetryTurnID >= 0 {
		prepared, sync, err := h.service.PrepareSyncConfirmation(r.Context(), sessionID, request.Changes[0], request.RetryTurnID)
		if err != nil {
			writePendingJSON(w, nil, err)
			return
		}
		if sync {
			if prepared.Replay {
				respond.JSON(w, http.StatusOK, prepared.Turn)
			} else {
				h.service.RunSync(prepared, turnStream(w))
			}
			return
		}
	}
	if request.RetryTurnID != 0 {
		writePendingJSON(w, nil, systemagent.ErrInvalidPendingSelection)
		return
	}
	changes, err := h.service.ConfirmPendingChanges(r.Context(), sessionID, request.Changes)
	writePendingJSON(w, systemagent.PendingChangePage{Changes: changes}, err)
}

func (h handlers) discardChanges(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return
	}
	var request struct {
		Changes []systemagent.PendingSelection `json:"changes"`
	}
	if !decodeRequest(w, r, 8000, &request) {
		writePendingJSON(w, nil, systemagent.ErrInvalidPendingSelection)
		return
	}
	changes, err := h.service.DiscardPendingChanges(r.Context(), sessionID, request.Changes)
	writePendingJSON(w, systemagent.PendingChangePage{Changes: changes}, err)
}

func (h handlers) discardChange(w http.ResponseWriter, r *http.Request) {
	sessionID, sessionOK := pathID(w, r, "sessionID")
	if !sessionOK {
		return
	}
	id, ok := pathID(w, r, "changeID")
	if !ok {
		return
	}
	change, err := h.service.DiscardPendingChange(r.Context(), sessionID, id)
	writePendingJSON(w, change, err)
}

func writePendingJSON(w http.ResponseWriter, data any, err error) {
	switch {
	case errors.Is(err, systemagent.ErrInvalidPendingSelection), errors.Is(err, systemagent.ErrInvalidPendingFilter):
		respond.Error(w, http.StatusBadRequest, err.Error(), "INVALID_PENDING_CHANGES")
	case errors.Is(err, systemagent.ErrSeparateSyncConfirmation):
		respond.Error(w, http.StatusConflict, err.Error(), "AGENT_SYNC_CONFIRMATION_REQUIRED")
	case errors.Is(err, systemagent.ErrPendingConflict):
		respond.Error(w, http.StatusConflict, err.Error(), "AGENT_PENDING_CONFLICT")
	default:
		writeJSON(w, http.StatusOK, data, err)
	}
}
