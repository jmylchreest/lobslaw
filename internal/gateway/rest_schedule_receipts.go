package gateway

import "net/http"

func (s *Server) handleScheduleReceipts(w http.ResponseWriter, r *http.Request, botID string) {
	if s.cfg.Hearth == nil {
		s.jsonErr(w, http.StatusNotFound, "schedule receipts are unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	claims := s.consoleClaims(r)
	if !authenticatedUploadClaims(claims) {
		s.jsonErr(w, http.StatusUnauthorized, "sign in to view schedule receipts")
		return
	}
	ops := s.consoleOperations()
	switch r.Method {
	case http.MethodGet:
		rows, err := ops.ScheduleReceipts(r.Context(), claims, botID)
		if err != nil {
			s.consoleOperationError(w, err, http.StatusInternalServerError)
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"receipts": rows})
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		if !chatRequestID.MatchString(id) {
			s.jsonErr(w, http.StatusBadRequest, "reminder id is required")
			return
		}
		if err := ops.CancelChatCommitment(r.Context(), claims, botID, id); err != nil {
			s.consoleOperationError(w, err, http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET or DELETE required")
	}
}
