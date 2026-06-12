package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"claude-search/internal/corpus"
	"claude-search/internal/index"
	"claude-search/internal/synth"
)

const usage = `claude-search - search across Claude Code conversations, memory, plans, and project context.

Usage:
  claude-search [global flags] <command> [args]

Commands:
  index           (re-)index all configured corpora (incremental by mtime)
  query QUERY     search the index (this is the default if no command is given)
  ask QUESTION    search + ask Claude to answer using the top results
  pick [QUERY]    interactive: pick a result to dig into, or type a question
  show PATH LINE  print the full body of one indexed message
  stats           show index statistics

Global flags:
  --db PATH       index database path (default ~/.local/share/claude-search/index.db)

Index flags:
  --force                 ignore mtime; full re-index
  --projects PATH[,...]   extra project roots to scan for CLAUDE.md / .claude/commands
  --no-auto-projects      do not auto-discover projects from ~/.claude/projects/
  --skip SOURCES          comma-separated source list to skip
                          (conversation,memory,plan,task,session,shell,project)

Query flags:
  -n N                top N results (default 10)
  --project STR       filter: project path substring
  --source STR        filter: source name (conversation|memory|plan|task|session|shell|project)
  --role STR          filter: role (user|assistant|thinking)
  --session STR       filter: session id (or task set id)
  --since DUR         filter: last DUR (e.g. 7d, 24h, 2h30m)
  --json              output as JSON

Ask flags (all query flags above, plus):
  --search Q          override the FTS query (default: the question itself)
  --dry-run           print the composed prompt instead of calling claude
  --raw               do not strip claude's wrapper output (e.g. costs)

Pick flags (all query flags above):
  Reads one line from stdin after printing results:
    <n>          open claude with result n as context
    <n>,<m>,...  open claude with those results as context
    a            open claude with all printed results as context
    <free text>  treat as a question against all printed results
    q / empty    quit
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	// Global flags first, then dispatch.
	dbPath := ""
	rest := []string{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h", "--help":
			fmt.Print(usage)
			return nil
		case "--db":
			if i+1 >= len(args) {
				return fmt.Errorf("--db requires a value")
			}
			dbPath = args[i+1]
			i++
		default:
			rest = append(rest, args[i])
		}
	}
	if dbPath == "" {
		p, err := index.DefaultPath()
		if err != nil {
			return err
		}
		dbPath = p
	}

	if len(rest) == 0 {
		fmt.Print(usage)
		return nil
	}
	cmd := rest[0]
	cmdArgs := rest[1:]

	switch cmd {
	case "index":
		return runIndex(dbPath, cmdArgs)
	case "stats":
		return runStats(dbPath)
	case "show":
		return runShow(dbPath, cmdArgs)
	case "query":
		return runQuery(dbPath, cmdArgs)
	case "ask":
		return runAsk(dbPath, cmdArgs)
	case "pick":
		return runPick(dbPath, cmdArgs)
	default:
		// Treat as implicit query.
		return runQuery(dbPath, rest)
	}
}

// --- index ---

func runIndex(dbPath string, args []string) error {
	fs := flag.NewFlagSet("index", flag.ExitOnError)
	force := fs.Bool("force", false, "ignore mtime; full re-index")
	projectsFlag := fs.String("projects", "", "comma-separated project roots to scan")
	noAuto := fs.Bool("no-auto-projects", false, "skip auto-discovery of projects from ~/.claude/projects/")
	skipFlag := fs.String("skip", "", "comma-separated sources to skip")
	if err := fs.Parse(args); err != nil {
		return err
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	claudeRoot := filepath.Join(home, ".claude")

	skip := parseSet(*skipFlag)

	db, err := index.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	known, err := db.KnownPaths()
	if err != nil {
		return err
	}
	stillThere := make(map[string]struct{})

	type job struct {
		source string
		path   string
		parse  func() (index.FileBatch, error)
	}
	var jobs []job

	if !skip["conversation"] {
		paths, err := corpus.ConversationFiles(claudeRoot)
		if err != nil {
			return fmt.Errorf("list conversation files: %w", err)
		}
		for _, p := range paths {
			pp := p
			jobs = append(jobs, job{source: "conversation", path: pp, parse: func() (index.FileBatch, error) { return corpus.ParseConversationFile(pp) }})
		}
	}
	if !skip["memory"] {
		paths, err := corpus.MemoryFiles(claudeRoot)
		if err != nil {
			return err
		}
		for _, p := range paths {
			pp := p
			jobs = append(jobs, job{source: "memory", path: pp, parse: func() (index.FileBatch, error) { return corpus.ParseMemoryFile(pp) }})
		}
	}
	if !skip["plan"] {
		paths, err := corpus.PlanFiles(claudeRoot)
		if err != nil {
			return err
		}
		for _, p := range paths {
			pp := p
			jobs = append(jobs, job{source: "plan", path: pp, parse: func() (index.FileBatch, error) { return corpus.ParsePlanFile(pp) }})
		}
	}
	if !skip["session"] {
		paths, err := corpus.SessionFiles(claudeRoot)
		if err != nil {
			return err
		}
		for _, p := range paths {
			pp := p
			jobs = append(jobs, job{source: "session", path: pp, parse: func() (index.FileBatch, error) { return corpus.ParseSessionFile(pp) }})
		}
	}
	if !skip["task"] {
		paths, err := corpus.TaskFiles(claudeRoot)
		if err != nil {
			return err
		}
		for _, p := range paths {
			pp := p
			jobs = append(jobs, job{source: "task", path: pp, parse: func() (index.FileBatch, error) { return corpus.ParseTaskFile(pp) }})
		}
	}
	if !skip["shell"] {
		if hp, ok := corpus.HistoryFile(claudeRoot); ok {
			jobs = append(jobs, job{source: "shell", path: hp, parse: func() (index.FileBatch, error) { return corpus.ParseHistoryFile(hp) }})
		}
	}
	if !skip["project"] {
		projectRoots := map[string]struct{}{}
		if !*noAuto {
			discovered, err := corpus.AutoDiscoverProjects(claudeRoot)
			if err != nil {
				return err
			}
			for _, p := range discovered {
				projectRoots[p] = struct{}{}
			}
		}
		for _, p := range splitCSV(*projectsFlag) {
			abs, err := filepath.Abs(p)
			if err == nil {
				projectRoots[abs] = struct{}{}
			}
		}
		for root := range projectRoots {
			files, err := corpus.ProjectContextFiles(root)
			if err != nil {
				continue
			}
			for _, p := range files {
				pp, rr := p, root
				jobs = append(jobs, job{source: "project", path: pp, parse: func() (index.FileBatch, error) { return corpus.ParseProjectContextFile(pp, rr) }})
			}
		}
	}

	counts := map[string]int{}
	skipped := 0
	var failed []string
	for _, j := range jobs {
		stillThere[j.path] = struct{}{}
		if !*force {
			info, err := os.Stat(j.path)
			if err != nil {
				continue
			}
			need, err := db.FileNeedsIndex(j.path, info.ModTime().Unix())
			if err != nil {
				return err
			}
			if !need {
				skipped++
				continue
			}
		}
		batch, err := j.parse()
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", j.path, err))
			continue
		}
		if err := db.WriteBatch(batch); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", j.path, err))
			continue
		}
		counts[j.source] += len(batch.Docs)
	}

	// Drop files that vanished.
	removed := 0
	for p := range known {
		if _, ok := stillThere[p]; !ok {
			if err := db.ForgetFile(p); err == nil {
				removed++
			}
		}
	}

	fmt.Printf("Indexed %d files (%d skipped, %d gone)\n", len(jobs)-skipped, skipped, removed)
	srcs := make([]string, 0, len(counts))
	for s := range counts {
		srcs = append(srcs, s)
	}
	sort.Strings(srcs)
	for _, s := range srcs {
		fmt.Printf("  %s: %d new docs\n", s, counts[s])
	}
	if len(failed) > 0 {
		fmt.Fprintf(os.Stderr, "\n%d files failed:\n", len(failed))
		for _, m := range failed {
			fmt.Fprintln(os.Stderr, "  -", m)
		}
	}
	return nil
}

// --- query ---

// searchFlags holds the common search-related flags shared by query/ask/pick.
type searchFlags struct {
	n       int
	project string
	source  string
	role    string
	session string
	since   string
}

func addSearchFlags(fs *flag.FlagSet) *searchFlags {
	s := &searchFlags{}
	fs.IntVar(&s.n, "n", 10, "top N results")
	fs.StringVar(&s.project, "project", "", "project substring filter")
	fs.StringVar(&s.source, "source", "", "source filter")
	fs.StringVar(&s.role, "role", "", "role filter")
	fs.StringVar(&s.session, "session", "", "session id filter")
	fs.StringVar(&s.since, "since", "", "since duration (e.g. 7d, 24h)")
	return s
}

func (s *searchFlags) filters() (index.Filters, error) {
	f := index.Filters{
		Project: s.project,
		Source:  s.source,
		Role:    s.role,
		Session: s.session,
	}
	if s.since != "" {
		dur, err := parseDuration(s.since)
		if err != nil {
			return f, fmt.Errorf("--since: %w", err)
		}
		f.Since = time.Now().Add(-dur)
	}
	return f, nil
}

func runQuery(dbPath string, args []string) error {
	fs := flag.NewFlagSet("query", flag.ExitOnError)
	sf := addSearchFlags(fs)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("query required")
	}
	query := strings.Join(fs.Args(), " ")

	filters, err := sf.filters()
	if err != nil {
		return err
	}

	db, err := index.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	hits, err := db.Search(query, filters, sf.n)
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(hits)
	}

	if len(hits) == 0 {
		fmt.Println("(no results)")
		return nil
	}
	for i, h := range hits {
		printHit(i+1, h)
	}
	return nil
}

// --- ask ---

func runAsk(dbPath string, args []string) error {
	fs := flag.NewFlagSet("ask", flag.ExitOnError)
	sf := addSearchFlags(fs)
	searchOverride := fs.String("search", "", "override the FTS query (default: the question itself)")
	dryRun := fs.Bool("dry-run", false, "print the composed prompt instead of calling claude")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("question required: claude-search ask \"...\"")
	}
	question := strings.Join(fs.Args(), " ")
	searchQuery := question
	if *searchOverride != "" {
		searchQuery = *searchOverride
	}

	filters, err := sf.filters()
	if err != nil {
		return err
	}
	db, err := index.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	hits, err := db.Search(searchQuery, filters, sf.n)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		fmt.Fprintln(os.Stderr, "(no results for that search — nothing to feed Claude)")
		return nil
	}

	prompt := synth.BuildPrompt(question, hits)

	if *dryRun {
		fmt.Print(prompt)
		return nil
	}

	fmt.Fprintf(os.Stderr, "Found %d excerpts (%d chars). Asking Claude...\n\n", len(hits), len(prompt))
	return invokeClaudePrint(prompt)
}

// invokeClaudePrint runs `claude -p` with the prompt fed on stdin and streams
// stdout/stderr through.
func invokeClaudePrint(prompt string) error {
	claudePath, err := exec.LookPath("claude")
	if err != nil {
		return fmt.Errorf("`claude` not found in PATH — install Claude Code or use --dry-run")
	}
	cmd := exec.Command(claudePath, "-p")
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// --- pick ---

func runPick(dbPath string, args []string) error {
	fs := flag.NewFlagSet("pick", flag.ExitOnError)
	sf := addSearchFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("query required: claude-search pick QUERY")
	}
	query := strings.Join(fs.Args(), " ")

	filters, err := sf.filters()
	if err != nil {
		return err
	}
	db, err := index.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	hits, err := db.Search(query, filters, sf.n)
	if err != nil {
		return err
	}
	db.Close() // release before exec'ing claude

	if len(hits) == 0 {
		fmt.Println("(no results)")
		return nil
	}
	for i, h := range hits {
		printHit(i+1, h)
	}

	fmt.Print("Pick result number(s) (e.g. 2 or 1,3,5 or 'a' for all), or type a question, or 'q' to quit:\n> ")
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	line = strings.TrimSpace(line)
	if line == "" || line == "q" {
		return nil
	}

	if selection, ok := parseSelection(line, len(hits)); ok {
		chosen := pickHits(hits, selection)
		ctx := synth.BuildContext(chosen, "")
		return launchClaudeInteractive(ctx)
	}

	// Free text → question against all results.
	prompt := synth.BuildPrompt(line, hits)
	return launchClaudeInteractive(prompt)
}

// parseSelection returns the 1-based indices the user picked. "a" means all.
// Returns (nil, false) if the line isn't a numeric selection.
func parseSelection(line string, max int) ([]int, bool) {
	if line == "a" || line == "all" {
		out := make([]int, max)
		for i := range out {
			out[i] = i + 1
		}
		return out, true
	}
	// Must be purely digits, commas, and whitespace.
	for _, r := range line {
		if !(r >= '0' && r <= '9') && r != ',' && r != ' ' {
			return nil, false
		}
	}
	parts := strings.Split(line, ",")
	var out []int
	seen := map[int]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > max || seen[n] {
			return nil, false
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func pickHits(hits []index.Hit, indices []int) []index.Hit {
	out := make([]index.Hit, 0, len(indices))
	for _, i := range indices {
		out = append(out, hits[i-1])
	}
	return out
}

// launchClaudeInteractive replaces the current process with `claude "<prompt>"`,
// dropping the user into an interactive session.
func launchClaudeInteractive(prompt string) error {
	claudePath, err := exec.LookPath("claude")
	if err != nil {
		return fmt.Errorf("`claude` not found in PATH")
	}
	fmt.Fprintf(os.Stderr, "Launching claude with %d chars of context...\n", len(prompt))
	return syscall.Exec(claudePath, []string{"claude", prompt}, os.Environ())
}

func printHit(idx int, h index.Hit) {
	when := "—"
	if h.TS > 0 {
		when = time.Unix(h.TS, 0).Format("2006-01-02 15:04")
	}
	parts := []string{when, h.Source}
	if h.Project != "" {
		parts = append(parts, shortenProject(h.Project))
	}
	if h.Role != "" {
		parts = append(parts, h.Role)
	}
	if h.SessionID != "" {
		parts = append(parts, shortSession(h.SessionID))
	}
	fmt.Printf("[%d] %s\n", idx, strings.Join(parts, " · "))
	fmt.Printf("    %s:%d\n", h.Path, h.LineNo)
	snippet := strings.ReplaceAll(h.Snippet, "\n", " ")
	if len(snippet) > 400 {
		snippet = snippet[:400] + "..."
	}
	fmt.Printf("    > %s\n\n", snippet)
}

func shortenProject(p string) string {
	if home, err := os.UserHomeDir(); err == nil {
		if strings.HasPrefix(p, home) {
			return "~" + strings.TrimPrefix(p, home)
		}
	}
	return p
}

func shortSession(s string) string {
	if len(s) > 8 && strings.Count(s, "-") >= 4 {
		return s[:8]
	}
	return s
}

// --- show ---

func runShow(dbPath string, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: claude-search show PATH LINE")
	}
	path := args[0]
	line, err := strconv.Atoi(args[1])
	if err != nil {
		return fmt.Errorf("LINE must be an integer: %w", err)
	}
	db, err := index.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	hit, err := db.ShowMessage(path, line)
	if err != nil {
		return err
	}
	when := "—"
	if hit.TS > 0 {
		when = time.Unix(hit.TS, 0).Format(time.RFC3339)
	}
	fmt.Printf("source:    %s\n", hit.Source)
	fmt.Printf("project:   %s\n", hit.Project)
	fmt.Printf("session:   %s\n", hit.SessionID)
	fmt.Printf("role:      %s\n", hit.Role)
	fmt.Printf("timestamp: %s\n", when)
	fmt.Printf("path:      %s:%d\n", hit.Path, hit.LineNo)
	fmt.Println()
	fmt.Println(hit.Body)
	return nil
}

// --- stats ---

func runStats(dbPath string) error {
	db, err := index.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	s, err := db.Stats()
	if err != nil {
		return err
	}
	last := "—"
	if s.LastIndexed > 0 {
		last = time.Unix(s.LastIndexed, 0).Format(time.RFC3339)
	}
	if info, err := os.Stat(dbPath); err == nil {
		s.DBSizeBytes = info.Size()
	}
	fmt.Printf("DB:           %s\n", dbPath)
	fmt.Printf("DB size:      %.1f MB\n", float64(s.DBSizeBytes)/1024/1024)
	fmt.Printf("Total files:  %d\n", s.TotalFiles)
	fmt.Printf("Total docs:   %d\n", s.TotalDocs)
	fmt.Printf("Last indexed: %s\n", last)
	fmt.Println("By source:")
	srcs := make([]string, 0, len(s.BySource))
	for k := range s.BySource {
		srcs = append(srcs, k)
	}
	sort.Strings(srcs)
	for _, src := range srcs {
		fmt.Printf("  %-14s %d\n", src+":", s.BySource[src])
	}
	return nil
}

// --- helpers ---

func parseSet(csv string) map[string]bool {
	out := map[string]bool{}
	for _, p := range splitCSV(csv) {
		out[p] = true
	}
	return out
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseDuration extends time.ParseDuration with a "d" (days) suffix.
func parseDuration(s string) (time.Duration, error) {
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil {
			return 0, err
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}
