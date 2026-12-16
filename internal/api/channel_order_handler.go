package api

import (
	"net/http"
)

// setChannelOrderRequest is a sidebar drag: the children of ParentID ("" for
// the top-level channels), in their new order.
type setChannelOrderRequest struct {
	ParentID string   `json:"parent_id"`
	Order    []string `json:"order"`
}

// handleSetChannelOrder saves the order of a parent's channels or threads, so
// every sidebar shows it and it survives the app's storage. An id that isn't
// a child of parent_id is skipped.
func (s *Server) handleSetChannelOrder(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel store not configured") {
		return
	}
	var req setChannelOrderRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.store.SetChannelOrder(r.Context(), req.ParentID, req.Order); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if s.eventsHub != nil {
		s.eventsHub.BroadcastChannelsReordered(req.ParentID, req.Order)
	}
	w.WriteHeader(http.StatusNoContent)
}
