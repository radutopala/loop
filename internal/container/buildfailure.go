package container

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/radutopala/loop/internal/agent"
)

// ImageBuildError is a failed `docker build`, with everything it printed.
type ImageBuildError struct {
	Output string
	Err    error
}

// Error is the build's output and why the command failed.
func (e *ImageBuildError) Error() string {
	return "building image: " + e.Output + ": " + e.Err.Error()
}

// Unwrap returns why the command failed.
func (e *ImageBuildError) Unwrap() error { return e.Err }

// newImageBuildError wraps a failed build's output and error.
func newImageBuildError(output []byte, err error) error {
	return &ImageBuildError{Output: strings.TrimSpace(string(output)), Err: err}
}

const (
	// maxReasonLines and maxReasonLineLen bound a build failure's reason,
	// which goes out with every build status event.
	maxReasonLines   = 5
	maxReasonLineLen = 300
	// maxBuildLogLen bounds the build output kept per failed image; the end
	// is kept, where the error is.
	maxBuildLogLen = 64 << 10
)

// buildStepPrefixRe matches what BuildKit's plain output puts before a
// step's own line: the step number and the seconds since it started.
var buildStepPrefixRe = regexp.MustCompile(`^(?:#\d+ )?\d+\.\d+ `)

// buildErrorLineRe matches the lines of a step's output that tell why it
// failed.
var buildErrorLineRe = regexp.MustCompile(`(?i)^E: |\b(?:err|error|errors|fatal|failed|failure|cannot|can't|unable|denied|refused|not found|no such|timed out|timeout|unauthorized|forbidden|could not|couldn't|certificate)\b`)

// buildFailureReason is a build error cut down to what tells why it failed:
// the failed step's error lines for a docker build, else the error itself.
func buildFailureReason(err error) string {
	var build *ImageBuildError
	if !errors.As(err, &build) {
		return err.Error()
	}
	if agent.IsDiskFull(build.Output) {
		return agent.DiskFullNotice
	}
	lines := failedStepLines(build.Output)
	var reason []string
	for _, line := range lines {
		if buildErrorLineRe.MatchString(line) && !slices.Contains(reason, line) {
			reason = append(reason, line)
		}
	}
	if len(reason) == 0 {
		reason = lines
	}
	if len(reason) == 0 {
		reason = []string{finalBuildError(build)}
	}
	reason = slices.Clone(reason[max(len(reason)-maxReasonLines, 0):])
	for i, line := range reason {
		if r := []rune(line); len(r) > maxReasonLineLen {
			reason[i] = string(r[:maxReasonLineLen]) + "…"
		}
	}
	return strings.Join(reason, "\n")
}

// failedStepLines returns the output of the step that failed, which BuildKit
// repeats at the end between two rules, under a "> [2/4] RUN …" line. It's
// empty when no step ran, say when the base image can't be pulled.
func failedStepLines(output string) []string {
	const rule = "------"
	var lines []string
	in := false
	all := strings.Split(output, "\n")
	for i, line := range all {
		line = strings.TrimSpace(line)
		switch {
		case line == rule && in:
			return lines
		case line == rule:
			in = i+1 < len(all) && strings.HasPrefix(strings.TrimSpace(all[i+1]), "> [")
		case in && !strings.HasPrefix(line, "> ["):
			if line = strings.TrimSpace(buildStepPrefixRe.ReplaceAllString(line, "")); line != "" {
				lines = append(lines, line)
			}
		}
	}
	return nil
}

// finalBuildError is the last line of a failed build's output, which says
// what failed, or the command's own error when it printed nothing.
func finalBuildError(build *ImageBuildError) string {
	last := strings.TrimSpace(build.Output[strings.LastIndex(build.Output, "\n")+1:])
	if last == "" {
		return build.Err.Error()
	}
	return strings.TrimPrefix(last, "ERROR: ")
}

// buildLog is everything a failed build printed, its end when that's long,
// or the error of a build that never ran.
func buildLog(err error) string {
	log := err.Error()
	var build *ImageBuildError
	if errors.As(err, &build) {
		log = build.Output + "\n" + build.Err.Error()
	}
	if len(log) > maxBuildLogLen {
		log = "…" + strings.ToValidUTF8(log[len(log)-maxBuildLogLen:], "")
	}
	return log
}
