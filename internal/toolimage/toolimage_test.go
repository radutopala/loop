package toolimage

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const pngHeader = "\x89PNG\r\n\x1a\n"

func encode(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

type StoreSuite struct {
	suite.Suite
	dir   string
	store *Store
}

func TestStoreSuite(t *testing.T) { suite.Run(t, new(StoreSuite)) }

func (s *StoreSuite) SetupTest() {
	s.dir = filepath.Join(s.T().TempDir(), "tool-images")
	s.store = NewStore(s.dir)
}

func (s *StoreSuite) save(channelID, content string) string {
	name, err := s.store.Save(channelID, encode(content))
	s.Require().NoError(err)
	return name
}

func (s *StoreSuite) TestSaveAndRead() {
	tests := []struct {
		name, channelID, content, ext, mediaType string
	}{
		{"png", "ch1", pngHeader + "a", ".png", "image/png"},
		{"jpeg", "ch1", "\xff\xd8\xff\xe0", ".jpg", "image/jpeg"},
		{"gif", "ch1", "GIF89a", ".gif", "image/gif"},
		{"webp", "ch1", "RIFF\x00\x00\x00\x00WEBPVP8 ", ".webp", "image/webp"},
		{"channel id with a slash", "a/../b", pngHeader, ".png", "image/png"},
		{"channel id of dots", "..", pngHeader, ".png", "image/png"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			name := s.save(tt.channelID, tt.content)
			s.Require().Equal(tt.ext, filepath.Ext(name))
			got, mediaType, err := s.store.Read(tt.channelID, name)
			s.Require().NoError(err)
			s.Require().Equal(tt.content, string(got))
			s.Require().Equal(tt.mediaType, mediaType)
			s.Require().FileExists(filepath.Join(s.dir, channelDir(tt.channelID), name))
		})
	}
}

func (s *StoreSuite) TestSameImageIsKeptOnce() {
	s.Require().Equal(s.save("ch1", pngHeader), s.save("ch1", pngHeader))
	entries, err := os.ReadDir(filepath.Join(s.dir, "c-ch1"))
	s.Require().NoError(err)
	s.Require().Len(entries, 1)
}

func (s *StoreSuite) TestSaveRefuses() {
	tests := []struct{ name, data, err string }{
		{"not base64", "!!!", "decoding image"},
		{"not an image", encode("<svg onload=x>"), "unsupported image type"},
		{"too large", strings.Repeat("A", maxImageBytes*3/2), "image too large"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			_, err := s.store.Save("ch1", tt.data)
			s.Require().ErrorContains(err, tt.err)
			s.Require().NoDirExists(s.dir)
		})
	}
}

func (s *StoreSuite) TestSaveFolderErrors() {
	file := filepath.Join(s.T().TempDir(), "file")
	s.Require().NoError(os.WriteFile(file, nil, 0o600))
	_, err := NewStore(file).Save("ch1", encode(pngHeader))
	s.Require().ErrorContains(err, "opening image folder")

	// A channel's folder that is a link out of the store is not followed.
	outside := s.T().TempDir()
	s.Require().NoError(os.MkdirAll(s.dir, 0o700))
	s.Require().NoError(os.Symlink(outside, filepath.Join(s.dir, "c-ch1")))
	_, err = s.store.Save("ch1", encode(pngHeader))
	s.Require().ErrorContains(err, "writing image")
	entries, err := os.ReadDir(outside)
	s.Require().NoError(err)
	s.Require().Empty(entries)
}

func (s *StoreSuite) TestOldestGoFirst() {
	s.store.maxChannel = int64(2 * len(pngHeader+"1"))
	first, second := s.save("ch1", pngHeader+"1"), s.save("ch1", pngHeader+"2")
	old := time.Now().Add(-time.Hour)
	s.Require().NoError(os.Chtimes(filepath.Join(s.dir, "c-ch1", second), old, old))
	other := s.save("ch2", pngHeader+"1")
	third := s.save("ch1", pngHeader+"3")

	_, _, err := s.store.Read("ch1", second)
	s.Require().ErrorIs(err, fs.ErrNotExist)
	for channelID, names := range map[string][]string{"ch1": {first, third}, "ch2": {other}} {
		for _, name := range names {
			_, _, err := s.store.Read(channelID, name)
			s.Require().NoError(err)
		}
	}

	// The image just saved stays even when it alone is over the limit.
	s.store.maxChannel = 1
	last := s.save("ch1", pngHeader+"4")
	entries, err := os.ReadDir(filepath.Join(s.dir, "c-ch1"))
	s.Require().NoError(err)
	s.Require().Len(entries, 1)
	s.Require().Equal(last, entries[0].Name())
}

func (s *StoreSuite) TestReadRefuses() {
	valid := strings.Repeat("a", 32) + ".png"
	_, _, err := s.store.Read("ch1", valid)
	s.Require().ErrorIs(err, fs.ErrNotExist, "no store yet")

	s.save("ch1", pngHeader)
	s.Require().NoError(os.WriteFile(filepath.Join(s.dir, "c-ch1", valid), []byte("<html>"), 0o600))
	for _, name := range []string{valid, strings.Repeat("b", 32) + ".png", "../c-ch1/" + valid, "saving", ""} {
		_, _, err := s.store.Read("ch1", name)
		s.Require().ErrorIs(err, fs.ErrNotExist, name)
	}
}

func (s *StoreSuite) TestSweep() {
	exists := func(_ context.Context, channelID string) (bool, error) {
		if channelID == "unknown" {
			return false, errors.New("db down")
		}
		return channelID == "a/b", nil
	}
	s.Require().NoError(s.store.Sweep(s.T().Context(), exists), "no store yet")

	for _, channelID := range []string{"a/b", "gone", "unknown"} {
		s.save(channelID, pngHeader)
	}
	for _, dir := range []string{"other", "c-%zz"} {
		s.Require().NoError(os.Mkdir(filepath.Join(s.dir, dir), 0o700))
	}
	s.Require().ErrorContains(s.store.Sweep(s.T().Context(), exists), "db down")

	entries, err := os.ReadDir(s.dir)
	s.Require().NoError(err)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	s.Require().ElementsMatch([]string{"c-a%2Fb", "c-unknown", "other", "c-%zz"}, left)
}

func TestSweepFolderError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.ErrorContains(t, NewStore(file).Sweep(t.Context(), nil), "opening image folder")
}
