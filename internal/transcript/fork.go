package transcript

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// Forker forks sessions by copying their transcripts: the copy, under a new
// session id, is a session of its own that claude --resume picks up as is,
// with nothing written to the source's conversation.
type Forker struct {
	// Home is the home directory the transcripts live under.
	Home func() (string, error)
	// NewID makes the forked session's id.
	NewID func() string
	// Clone copies file src to new file dst, sharing its blocks where the
	// file system can (copy on write). An error falls back to a plain copy.
	Clone func(src, dst string) error
}

// NewForker returns a Forker for the user's transcripts.
func NewForker() *Forker {
	return &Forker{Home: os.UserHomeDir, NewID: uuid.NewString, Clone: clone}
}

// Fork copies the transcript of session sessionID, run in srcDir, to a new
// session run in dstDir, and returns the new session's id. A cut keeps the
// transcript up to and including the line of entry cut and drops the rest,
// as a rewind does; with no cut, or one the transcript doesn't have, the
// copy keeps all of it. A last line still being written is left out.
func (f *Forker) Fork(srcDir, sessionID, dstDir, cut string) (string, error) {
	home, err := f.Home()
	if err != nil {
		return "", fmt.Errorf("getting home dir: %w", err)
	}
	src, err := Path(home, srcDir, sessionID)
	if err != nil {
		return "", err
	}
	newID := f.NewID()
	dst, err := Path(home, dstDir, newID)
	if err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("opening the session transcript: %w", err)
	}
	defer func() { _ = in.Close() }()
	end, err := cutOffset(in, cut)
	if err != nil {
		return "", fmt.Errorf("reading the session transcript: %w", err)
	}
	if end == 0 {
		return "", errors.New("the session transcript is empty")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", fmt.Errorf("creating the transcript dir: %w", err)
	}
	// The copy is only renamed into place once whole, so a failure never
	// leaves a broken session behind.
	tmp := dst + ".partial"
	if err := f.copyTo(in, src, tmp, end); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("copying the session transcript: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("copying the session transcript: %w", err)
	}
	return newID, nil
}

// copyTo writes the first end bytes of src, open as in, to new file dst.
// The source may grow meanwhile (a run still writing it): the clone, or the
// copy, is cut back to end.
func (f *Forker) copyTo(in *os.File, src, dst string, end int64) error {
	if f.Clone(src, dst) != nil {
		_, err := in.Seek(0, io.SeekStart)
		var out *os.File
		if err == nil {
			out, err = os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}
		if err != nil {
			return err
		}
		_, err = io.CopyN(out, in, end)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	}
	return os.Truncate(dst, end)
}

// cutOffset reads a transcript and returns the offset just past the line of
// entry cut, or, without one, just past its last whole line.
func cutOffset(r io.Reader, cut string) (int64, error) {
	var needle []byte
	if cut != "" {
		// Only the entry's own uuid field matches: parentUuid and leafUuid
		// differ in case, and a quote inside a JSON string is escaped.
		needle = []byte(`"uuid":"` + cut + `"`)
	}
	br := bufio.NewReader(r)
	var end int64
	for {
		line, err := br.ReadBytes('\n')
		if err == io.EOF {
			return end, nil
		}
		if err != nil {
			return 0, err
		}
		end += int64(len(line))
		if needle != nil && bytes.Contains(line, needle) {
			return end, nil
		}
	}
}
