// Package toolimage keeps the images tools returned, such as screenshots,
// so the chat can show them. Each channel has a folder of them, and a saved
// image is named after its content.
package toolimage

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	// maxImageBytes is the largest image kept.
	maxImageBytes = 16 * 1024 * 1024
	// maxChannelBytes is how much a channel's images may take; past it the
	// oldest go.
	maxChannelBytes = 200 * 1024 * 1024
	// channelPrefix starts each channel's folder name, so an id such as ".."
	// can't name another folder.
	channelPrefix = "c-"
	tmpName       = "saving"
)

// extensions are the image types kept, by what the content itself is.
var extensions = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

var nameRe = regexp.MustCompile(`^[0-9a-f]{32}\.(png|jpg|gif|webp)$`)

// Store keeps the images under one folder. Everything goes through an
// os.Root, so a symlink planted in it can't lead outside.
type Store struct {
	dir        string
	maxChannel int64
	mu         sync.Mutex // one save or sweep at a time
}

// NewStore returns a store that keeps its images under dir, which is made
// with the first image.
func NewStore(dir string) *Store {
	return &Store{dir: dir, maxChannel: maxChannelBytes}
}

func channelDir(channelID string) string {
	return channelPrefix + url.PathEscape(channelID)
}

// Save keeps a base64-encoded image of the channel and returns its name.
func (s *Store) Save(channelID, data string) (string, error) {
	if base64.StdEncoding.DecodedLen(len(data)) > maxImageBytes {
		return "", errors.New("image too large")
	}
	img, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", fmt.Errorf("decoding image: %w", err)
	}
	ext, ok := extensions[http.DetectContentType(img)]
	if !ok {
		return "", errors.New("unsupported image type")
	}
	sum := sha256.Sum256(img)
	name := hex.EncodeToString(sum[:16]) + ext

	s.mu.Lock()
	defer s.mu.Unlock()
	_ = os.MkdirAll(s.dir, 0o700) // opening it reports a failure
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return "", fmt.Errorf("opening image folder: %w", err)
	}
	defer root.Close()
	dir := channelDir(channelID)
	err = root.MkdirAll(dir, 0o700)
	if err == nil {
		err = root.WriteFile(path.Join(dir, tmpName), img, 0o600)
	}
	if err == nil {
		err = root.Rename(path.Join(dir, tmpName), path.Join(dir, name))
	}
	if err != nil {
		return "", fmt.Errorf("writing image: %w", err)
	}
	s.prune(root, dir, name)
	return name, nil
}

// prune deletes the channel's oldest images until the rest fit, sparing
// keep. What can't be read or deleted is left for the next save.
func (s *Store) prune(root *os.Root, dir, keep string) {
	entries, _ := fs.ReadDir(root.FS(), dir)
	var total int64
	var images []fs.FileInfo
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			total += info.Size()
			images = append(images, info)
		}
	}
	slices.SortFunc(images, func(a, b fs.FileInfo) int {
		return cmp.Or(a.ModTime().Compare(b.ModTime()), strings.Compare(a.Name(), b.Name()))
	})
	for _, info := range images {
		if total <= s.maxChannel {
			return
		}
		if info.Name() != keep && root.Remove(path.Join(dir, info.Name())) == nil {
			total -= info.Size()
		}
	}
}

// Read returns a saved image and its media type. The error is
// fs.ErrNotExist when the channel has none by that name.
func (s *Store) Read(channelID, name string) ([]byte, string, error) {
	if !nameRe.MatchString(name) {
		return nil, "", fs.ErrNotExist
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	img, err := root.ReadFile(path.Join(channelDir(channelID), name))
	if err != nil {
		return nil, "", err
	}
	mediaType := http.DetectContentType(img)
	if _, ok := extensions[mediaType]; !ok {
		return nil, "", fs.ErrNotExist
	}
	return img, mediaType, nil
}

// Sweep deletes the images of the channels exists reports gone. A channel
// it can't tell about keeps its images.
func (s *Store) Sweep(ctx context.Context, exists func(ctx context.Context, channelID string) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("opening image folder: %w", err)
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	errs := []error{err}
	for _, e := range entries {
		escaped, ok := strings.CutPrefix(e.Name(), channelPrefix)
		if !ok {
			continue
		}
		channelID, err := url.PathUnescape(escaped)
		if err != nil {
			continue
		}
		found, err := exists(ctx, channelID)
		if err == nil && !found {
			err = root.RemoveAll(e.Name())
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
