package orchestrator

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/db"
)

type PromptAuthorsSuite struct {
	suite.Suite
}

func TestPromptAuthorsSuite(t *testing.T) {
	suite.Run(t, new(PromptAuthorsSuite))
}

// The prompts Loop writes itself are left out of a search for the user's own
// messages, and a live session's turns, which the user typed, are not.
func (s *PromptAuthorsSuite) TestLoopPromptAuthors() {
	tests := []struct {
		author string
		loops  bool
	}{
		{scheduledTaskAuthorID, true},
		{learnAuthorID, true},
		{explainAuthorID, true},
		{pluginAuthorID, true},
		{promptEditAuthorID, true},
		{liveAuthorID, false},
	}
	for _, tt := range tests {
		require.Equal(s.T(), tt.loops, slices.Contains(db.LoopPromptAuthors, tt.author), tt.author)
	}
}
