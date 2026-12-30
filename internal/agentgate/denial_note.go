package agentgate

import (
	"fmt"
	"strings"

	"github.com/radutopala/loop/internal/types"
)

// denialNoteTargetMax caps how much of a request's target a denial note
// quotes, in runes.
const denialNoteTargetMax = 200

// SourceChat is the ApprovalRequest.Source of the chat agent's own
// processes, as opposed to a terminal pane's.
const SourceChat = "chat"

// ChatShellLeaf is the LOOP_TERMINAL_LEAF of a shell the user opens in the
// chat's own container (the Shell view). It tells the shell's requests from
// the chat agent's, which come from the same container.
const ChatShellLeaf = "chat-shell"

const sourceChatShell = "terminal:" + ChatShellLeaf

// CardSource is the source to show a request's approval card under. The
// Shell view has no cards of its own: the chat beside it shows them.
func CardSource(source string) string {
	if source == sourceChatShell {
		return SourceChat
	}
	return source
}

// DenialNote is what to tell the chat agent about a request that was denied:
// the blocked call itself only shows it a bare "Operation not permitted" or
// a 403. It is "" for outcomes that need no note: requests that were
// allowed, that came from a terminal, that a remembered decision or a limit
// answered, or whose caller is gone.
func DenialNote(req ApprovalRequest, out Outcome) string {
	if req.Source != SourceChat || out.Decision != types.DecisionDeny {
		return ""
	}
	target := quoteTarget(req.Target)
	switch {
	case out.Reason == reasonTimeout:
		return fmt.Sprintf("Loop gate: the approval request for %s timed out after %d minutes with no answer, so it was blocked. The user may be away. Ask before trying it again, and don't work around it.",
			target, int(ApprovalTimeout.Minutes()))
	case out.Reason == "" && out.Actor != "" && out.Actor != actorContainerGone:
		return fmt.Sprintf("Loop gate: the user denied the approval request for %s, so it was blocked. Don't try it again or work around it unless the user asks.", target)
	}
	return ""
}

// quoteTarget quotes a request's target on one line, shortened to
// denialNoteTargetMax. The agent chose the target, so it must not be able to
// pass for the note's own words.
func quoteTarget(target string) string {
	runes := []rune(strings.TrimSpace(target))
	if len(runes) > denialNoteTargetMax {
		runes = append(runes[:denialNoteTargetMax], '…')
	}
	return fmt.Sprintf("%q", string(runes))
}
