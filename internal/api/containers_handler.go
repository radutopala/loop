package api

import (
	"context"
	"net/http"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
)

// containerResponse is a tracked container with the session it belongs to.
type containerResponse struct {
	*container.ContainerInfo
	// ChannelName is the session's name, empty when it no longer exists.
	ChannelName string `json:"channel_name,omitempty"`
	// OpenChannelID is the session a client opens for the container: its own,
	// or the one an unlisted session (a side chat, a learn pass) belongs to.
	OpenChannelID string `json:"open_channel_id,omitempty"`
}

// handleListContainers returns all tracked containers.
func (s *Server) handleListContainers(w http.ResponseWriter, r *http.Request) {
	if s.containerRegistry == nil {
		http.Error(w, "container registry not configured", http.StatusServiceUnavailable)
		return
	}
	channels := map[string]*db.Channel{}
	containers := []containerResponse{}
	for _, info := range s.containerRegistry.List() {
		ch, ok := channels[info.ChannelID]
		if !ok {
			ch = s.containerChannel(r.Context(), info.ChannelID)
			channels[info.ChannelID] = ch
		}
		res := containerResponse{ContainerInfo: info}
		if ch != nil {
			res.ChannelName = ch.Name
			res.OpenChannelID = ch.ChannelID
			if db.IsUnlistedKind(ch.Kind) {
				res.OpenChannelID = ch.ParentID
			}
		}
		containers = append(containers, res)
	}
	writeHTTPJSON(w, http.StatusOK, containers, s.logger)
}

// containerChannel returns the session a container belongs to, or nil. One
// that can't be read leaves its containers unnamed rather than unlisted.
func (s *Server) containerChannel(ctx context.Context, channelID string) *db.Channel {
	ch, err := s.store.GetChannel(ctx, channelID)
	if err != nil {
		s.logger.Warn("naming a container's session", "channel_id", channelID, "error", err)
		return nil
	}
	return ch
}
