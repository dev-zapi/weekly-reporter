package agent

import (
	"database/sql"
	"errors"
	"net/http"

	systemagent "github.com/dev-zapi/weekly-reporter/internal/agent"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
	"github.com/go-chi/chi/v5"
)

func (h handlers) reviewProposal(w http.ResponseWriter, r *http.Request) {
	sessionID, proposalID, ok := proposalIDs(w, r)
	if !ok {
		return
	}
	review, err := h.service.ReviewProposal(r.Context(), sessionID, proposalID)
	writeProposalJSON(w, review, err)
}

func (h handlers) acceptProposal(w http.ResponseWriter, r *http.Request) {
	sessionID, proposalID, ok := proposalIDs(w, r)
	if !ok {
		return
	}
	var input struct {
		ExpectedFinalRevision           *int64 `json:"expectedFinalRevision"`
		ExpectedAnnotationReviewVersion string `json:"expectedAnnotationReviewVersion"`
	}
	if !decodeRequest(w, r, 2_000, &input) || input.ExpectedFinalRevision == nil || *input.ExpectedFinalRevision < 0 {
		respond.Error(w, http.StatusBadRequest, "Provide the reviewed final revision.", "INVALID_AGENT_INPUT")
		return
	}
	adoption, err := h.service.AcceptProposal(r.Context(), sessionID, proposalID, *input.ExpectedFinalRevision, input.ExpectedAnnotationReviewVersion)
	writeProposalJSON(w, adoption, err)
}

func (h handlers) rejectProposal(w http.ResponseWriter, r *http.Request) {
	sessionID, proposalID, ok := proposalIDs(w, r)
	if !ok {
		return
	}
	proposal, err := h.service.RejectProposal(r.Context(), sessionID, proposalID)
	writeProposalJSON(w, proposal, err)
}

func (h handlers) listFinalSources(w http.ResponseWriter, r *http.Request) {
	reportID, ok := pathID(w, r, "reportID")
	if !ok {
		return
	}
	audience, ok := proposalAudience(w, r)
	if !ok {
		return
	}
	sources, err := h.service.FinalSources(r.Context(), reportID, audience)
	writeProposalJSON(w, sources, err)
}

func (h handlers) legacyFinalSource(w http.ResponseWriter, r *http.Request) {
	reportID, ok := pathID(w, r, "reportID")
	if !ok {
		return
	}
	proposalID, ok := pathID(w, r, "proposalID")
	if !ok {
		return
	}
	audience, ok := proposalAudience(w, r)
	if !ok {
		return
	}
	source, err := h.service.LegacyFinalSource(r.Context(), reportID, audience, proposalID)
	writeProposalJSON(w, source, err)
}

func proposalIDs(w http.ResponseWriter, r *http.Request) (int64, int64, bool) {
	sessionID, ok := pathID(w, r, "sessionID")
	if !ok {
		return 0, 0, false
	}
	proposalID, ok := pathID(w, r, "proposalID")
	return sessionID, proposalID, ok
}

func proposalAudience(w http.ResponseWriter, r *http.Request) (string, bool) {
	audience := chi.URLParam(r, "audience")
	if !reports.ValidAudience(audience) {
		respond.Error(w, http.StatusBadRequest, "Provide an explicit leadership or personal audience.", "INVALID_AGENT_INPUT")
		return "", false
	}
	return audience, true
}

func writeProposalJSON(w http.ResponseWriter, data any, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respond.Error(w, http.StatusNotFound, "Proposal or report not found.", "AGENT_PROPOSAL_NOT_FOUND")
	case errors.Is(err, reports.ErrSourceRevisionConflict):
		respond.Error(w, http.StatusConflict, "The source draft changed. Read the new writing materials before drafting again.", "SOURCE_REVISION_CONFLICT")
	case errors.Is(err, reports.ErrFinalRevisionConflict):
		respond.Error(w, http.StatusConflict, "The final changed. Review the updated differences before adopting.", "FINAL_REVISION_CONFLICT")
	case errors.Is(err, systemagent.ErrAnnotationReviewConflict),
		errors.Is(err, reportannotations.ErrRevisionConflict),
		errors.Is(err, reportannotations.ErrStatusConflict),
		errors.Is(err, reportannotations.ErrMissingAnnotation),
		errors.Is(err, reportannotations.ErrAnchorConflict),
		errors.Is(err, reportannotations.ErrAmbiguousAnchor),
		errors.Is(err, reportannotations.ErrInvalidAnchor),
		errors.Is(err, reportannotations.ErrInvalidHandling),
		errors.Is(err, reportannotations.ErrEmptyReply),
		errors.Is(err, reportannotations.ErrInvalidRevision):
		respond.Error(w, http.StatusConflict, err.Error(), "ANNOTATION_REVIEW_CONFLICT")
	case errors.Is(err, systemagent.ErrAgentGenerationPaused):
		respond.Error(w, http.StatusConflict, err.Error(), "AGENT_GENERATION_PAUSED")
	case errors.Is(err, systemagent.ErrProposalReviewed):
		respond.Error(w, http.StatusConflict, err.Error(), "PROPOSAL_ALREADY_REVIEWED")
	default:
		writeJSON(w, http.StatusOK, data, err)
	}
}
