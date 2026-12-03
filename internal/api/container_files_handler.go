package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/radutopala/loop/internal/container"
)

// ContainerFiles reads files out of agent containers, running or stopped.
type ContainerFiles interface {
	StatContainerFile(ctx context.Context, containerID, path string) (int64, error)
	ReadContainerFile(ctx context.Context, containerID, path string, limit int64) ([]byte, error)
}

// SetContainerFiles configures how chat links to files in agent containers
// are checked and read.
func (s *Server) SetContainerFiles(f ContainerFiles) {
	s.containerFiles = f
}

type containerFilesExistsRequest struct {
	ContainerID string   `json:"container_id"`
	Paths       []string `json:"paths"`
}

type containerFileExistsResult struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
}

type containerFilesExistsResponse struct {
	Results []containerFileExistsResult `json:"results"`
}

// channelContainer reports whether containerID is the channel's shell
// container, where the editor's language servers run, or an agent
// container that ran for channelID, for its parent, or for one of its
// threads: a task's container runs for the channel while its replies go to
// a thread.
func (s *Server) channelContainer(ctx context.Context, channelID, containerID string) bool {
	info := s.containerRegistry.Get(containerID)
	if info == nil {
		return false
	}
	if info.Type == container.ContainerTypeShell {
		return info.ChannelID == channelID
	}
	if info.Type != container.ContainerTypeAgent {
		return false
	}
	if info.ChannelID == channelID {
		return true
	}
	for _, pair := range [][2]string{{channelID, info.ChannelID}, {info.ChannelID, channelID}} {
		ch, err := s.store.GetChannel(ctx, pair[0])
		if err == nil && ch != nil && ch.ParentID == pair[1] {
			return true
		}
	}
	return false
}

// containerFileRequest checks the services are set up and the container
// belongs to the channel, writing the error when not.
func (s *Server) containerFileRequest(w http.ResponseWriter, r *http.Request, containerID string) bool {
	if s.containerFiles == nil || s.containerRegistry == nil || s.store == nil {
		http.Error(w, "container files not configured", http.StatusNotImplemented)
		return false
	}
	if containerID == "" || !s.channelContainer(r.Context(), r.PathValue("id"), containerID) {
		http.Error(w, "container not found", http.StatusNotFound)
		return false
	}
	return true
}

// containerPath is p cleaned, when it is absolute; "" otherwise.
func containerPath(p string) string {
	if !strings.HasPrefix(p, "/") {
		return ""
	}
	return path.Clean(p)
}

func (s *Server) handleContainerFilesExists(w http.ResponseWriter, r *http.Request) {
	var req containerFilesExistsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if !s.containerFileRequest(w, r, req.ContainerID) {
		return
	}
	if len(req.Paths) > maxExistsBatch {
		req.Paths = req.Paths[:maxExistsBatch]
	}
	results := make([]containerFileExistsResult, 0, len(req.Paths))
	for _, p := range req.Paths {
		exists := false
		if cp := containerPath(p); cp != "" {
			_, err := s.containerFiles.StatContainerFile(r.Context(), req.ContainerID, cp)
			exists = err == nil
		}
		results = append(results, containerFileExistsResult{Path: p, Exists: exists})
	}
	writeHTTPJSON(w, http.StatusOK, containerFilesExistsResponse{Results: results}, s.logger)
}

func (s *Server) handleReadContainerFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	containerID := q.Get("container_id")
	if !s.containerFileRequest(w, r, containerID) {
		return
	}
	p := containerPath(q.Get("path"))
	if p == "" {
		http.Error(w, "path must be absolute", http.StatusBadRequest)
		return
	}
	data, err := s.containerFiles.ReadContainerFile(r.Context(), containerID, p, maxFileSize)
	switch {
	case errors.Is(err, container.ErrContainerFileMissing):
		http.Error(w, "file not found", http.StatusNotFound)
	case errors.Is(err, container.ErrContainerFileTooLarge):
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
	case err != nil:
		http.Error(w, "reading the file: "+err.Error(), http.StatusInternalServerError)
	default:
		writeTextOrBinary(w, data)
	}
}
