// Package synth turns search hits + a question into a prompt for the Claude CLI.
package synth

import (
	"fmt"
	"strings"
	"time"

	"claude-search/internal/index"
)

const (
	// MaxExcerptChars caps each individual excerpt body so a single huge message
	// doesn't crowd out the rest. Beyond this we add a "..." marker.
	MaxExcerptChars = 8000
	// MaxTotalChars caps the assembled excerpt section.
	MaxTotalChars = 200_000
)

// BuildPrompt composes a prompt that asks Claude to answer `question` using the
// supplied excerpts. The output is plain text — suitable to pass as a single
// arg to `claude -p` or as the initial prompt to an interactive session.
func BuildPrompt(question string, hits []index.Hit) string {
	var b strings.Builder
	b.WriteString("I'm trying to answer a question about my past work, " +
		"recorded in Claude Code conversations, notes, and project memory. " +
		"Below are excerpts retrieved by keyword search from my local corpus. " +
		"Each has a header (when, where, who, path:line) so you can attribute claims.\n\n")
	b.WriteString("Answer using ONLY these excerpts. ")
	b.WriteString("Cite the excerpt number(s) you draw from, like [3]. ")
	b.WriteString("If the excerpts don't fully answer the question, say what's missing — don't speculate.\n\n")

	if question != "" {
		b.WriteString("Question: ")
		b.WriteString(question)
		b.WriteString("\n\n")
	}

	writeExcerpts(&b, hits)
	return b.String()
}

// BuildContext composes a context dump without a question — used when the user
// picks a single result to open in a new interactive session.
func BuildContext(hits []index.Hit, intro string) string {
	var b strings.Builder
	if intro != "" {
		b.WriteString(intro)
		b.WriteString("\n\n")
	}
	b.WriteString("Context from my past Claude Code work " +
		"(retrieved by keyword search; each has a header so you can attribute claims):\n\n")
	writeExcerpts(&b, hits)
	return b.String()
}

func writeExcerpts(b *strings.Builder, hits []index.Hit) {
	written := 0
	for i, h := range hits {
		header := excerptHeader(i+1, h)
		body := h.Body
		truncated := false
		if len(body) > MaxExcerptChars {
			body = body[:MaxExcerptChars]
			truncated = true
		}
		// Stop adding excerpts if we'd blow past the total budget.
		need := len(header) + len(body) + 16
		if written > 0 && written+need > MaxTotalChars {
			fmt.Fprintf(b, "\n[%d remaining excerpts omitted to stay within size limit]\n", len(hits)-i)
			break
		}
		b.WriteString(header)
		b.WriteString(body)
		if truncated {
			b.WriteString("\n...[excerpt truncated]")
		}
		b.WriteString("\n\n")
		written += need
	}
}

func excerptHeader(n int, h index.Hit) string {
	when := "unknown"
	if h.TS > 0 {
		when = time.Unix(h.TS, 0).Format("2006-01-02 15:04")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "=== Excerpt %d ===\n", n)
	fmt.Fprintf(&b, "When:    %s\n", when)
	if h.Project != "" {
		fmt.Fprintf(&b, "Project: %s\n", h.Project)
	}
	role := h.Role
	if role == "" {
		role = "n/a"
	}
	fmt.Fprintf(&b, "Source:  %s (%s)\n", h.Source, role)
	if h.SessionID != "" {
		fmt.Fprintf(&b, "Session: %s\n", h.SessionID)
	}
	fmt.Fprintf(&b, "Path:    %s:%d\n\n", h.Path, h.LineNo)
	return b.String()
}
