// Package review keeps the review notes of a worktree and turns them into a prompt for an agent.
package review

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git"
)

// Kind tells how much a note matters.
type Kind string

// Target tells what a note is about.
type Target string

// Anchor ties a note to its place. Code and Hash let Arbor find the lines again after an edit.
type Anchor struct {
	Target  Target `json:"target"`
	Path    string `json:"path"`
	Side    string `json:"side"`
	Line    int    `json:"line"`
	EndLine int    `json:"end_line"`
	Code    string `json:"code"`
	Hash    string `json:"hash"`
	Symbol  string `json:"symbol"`
	Commit  string `json:"commit"`
}

// Note is one review note. The last three fields come from a read and are not stored.
type Note struct {
	ID   string `json:"id"`
	Kind Kind   `json:"kind"`
	Text string `json:"text"`
	Anchor
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	CurrentLine    int       `json:"current_line"`
	CurrentEndLine int       `json:"current_end_line"`
	Outdated       bool      `json:"outdated"`
}

// Round is a set of notes that the reviewer closed.
type Round struct {
	Round    int       `json:"round"`
	ClosedAt time.Time `json:"closed_at"`
	Notes    []Note    `json:"notes"`
}

// Book is the notes file of one worktree. Revision is a decimal counter. Each write adds one.
type Book struct {
	Worktree     string  `json:"worktree"`
	WorktreePath string  `json:"worktree_path"`
	Branch       string  `json:"branch"`
	Revision     string  `json:"revision"`
	Round        int     `json:"round"`
	Notes        []Note  `json:"notes"`
	Rounds       []Round `json:"rounds,omitempty"`
}

// Checkout is a worktree that has notes. Ops fill it from the scan result.
type Checkout struct {
	ID     string
	Path   string
	Branch string
	Base   string
	Main   bool
}

// NewNote is the input of Add. An empty Target comes from the other fields.
type NewNote struct {
	Kind    Kind
	Text    string
	Path    string
	Side    string
	Symbol  string
	Line    int
	EndLine int
	Target  Target
}

// Change is the input of Edit. A nil field stays as it is.
type Change struct {
	Kind *Kind
	Text *string
}

// publisher sends change hints. *events.Hub is one.
type publisher interface{ Publish(events.Event) }

// NoteStore keeps the notes files in `<git common dir>/arbor/notes`.
type NoteStore struct {
	git     *git.Runner
	files   *files.Service
	pub     publisher
	resolve func(ctx context.Context, id string) (Checkout, error)
	now     func() time.Time
	log     *slog.Logger
}

// fileBook is the form of a notes file.
type fileBook struct {
	Schema int `json:"x-arbor-notes"`
	Book
}

const (
	Must     Kind = "must"
	Should   Kind = "should"
	Nit      Kind = "nit"
	Question Kind = "question"

	OnLine   Target = "line"
	OnFile   Target = "file"
	OnSymbol Target = "symbol"
	OnChange Target = "change"

	SideNew = "new"
	SideOld = "old"

	// EventKind is the kind of the event that a change of the notes sends.
	EventKind = "notes.changed"

	schemaVersion = 1
	maxTextRunes  = 10000
	hashLen       = 16
)

// Sentinel errors. A domain error wraps one of them.
var (
	ErrNotFound   = errors.New("review: not found")
	ErrConflict   = errors.New("review: conflict")
	ErrValidation = errors.New("review: invalid input")
)

// NewNoteStore makes a store. resolve maps a worktree id to its checkout, for Signature.
func NewNoteStore(g *git.Runner, f *files.Service, pub publisher, resolve func(ctx context.Context, id string) (Checkout, error), now func() time.Time) *NoteStore {
	return &NoteStore{git: g, files: f, pub: pub, resolve: resolve, now: now, log: slog.Default().With("source", "review")}
}

// Kinds lists the kinds in the order of a prompt.
func Kinds() []Kind {
	return []Kind{Must, Should, Question, Nit}
}

func (k Kind) rank() int {
	return slices.Index(Kinds(), k)
}

// Add stores a new note. Side old reads the file at the merge base. ifMatch "" skips the revision check.
func (s *NoteStore) Add(ctx context.Context, c Checkout, n NewNote, ifMatch string) (Note, string, error) {
	if err := n.normalize(); err != nil {
		return Note{}, "", err
	}
	commit, err := s.git.ResolveCommit(ctx, c.Path, "HEAD")
	if err != nil {
		return Note{}, "", fmt.Errorf("find HEAD of %s: %w", c.Path, err)
	}
	now := s.now().UTC()
	note := Note{
		Kind: n.Kind, Text: n.Text, CreatedAt: now, UpdatedAt: now,
		Anchor: Anchor{Target: n.Target, Path: n.Path, Side: n.Side, Line: n.Line, EndLine: n.EndLine, Symbol: n.Symbol, Commit: commit},
	}
	if note.ID, err = newID(); err != nil {
		return Note{}, "", err
	}
	if err := s.anchor(ctx, c, &note.Anchor); err != nil {
		return Note{}, "", err
	}
	b, err := s.update(ctx, c, ifMatch, func(b *Book) error {
		b.Notes = append(b.Notes, note)
		return nil
	})
	if err != nil {
		return Note{}, "", err
	}
	return note, b.Revision, nil
}

// Edit changes the kind or the text of a note.
func (s *NoteStore) Edit(ctx context.Context, c Checkout, id string, ch Change, ifMatch string) (Note, string, error) {
	if ch.Kind == nil && ch.Text == nil {
		return Note{}, "", fmt.Errorf("%w: give a kind or a text", ErrValidation)
	}
	if ch.Kind != nil && ch.Kind.rank() < 0 {
		return Note{}, "", fmt.Errorf("%w: kind %q", ErrValidation, *ch.Kind)
	}
	if ch.Text != nil {
		if err := checkText(*ch.Text); err != nil {
			return Note{}, "", err
		}
	}
	var out Note
	b, err := s.update(ctx, c, ifMatch, func(b *Book) error {
		i := slices.IndexFunc(b.Notes, func(n Note) bool { return n.ID == id })
		if i < 0 {
			return fmt.Errorf("%w: note %s", ErrNotFound, id)
		}
		n := &b.Notes[i]
		if ch.Kind != nil {
			n.Kind = *ch.Kind
		}
		if ch.Text != nil {
			n.Text = *ch.Text
		}
		n.UpdatedAt = s.now().UTC()
		out = *n
		return nil
	})
	if err != nil {
		return Note{}, "", err
	}
	return out, b.Revision, nil
}

// Remove deletes a note.
func (s *NoteStore) Remove(ctx context.Context, c Checkout, id, ifMatch string) (string, error) {
	b, err := s.update(ctx, c, ifMatch, func(b *Book) error {
		i := slices.IndexFunc(b.Notes, func(n Note) bool { return n.ID == id })
		if i < 0 {
			return fmt.Errorf("%w: note %s", ErrNotFound, id)
		}
		b.Notes = slices.Delete(b.Notes, i, i+1)
		return nil
	})
	return b.Revision, err
}

// Close moves the open notes to the archive as the current round, and starts the next round.
// It gives the book and the number of notes that it archived.
func (s *NoteStore) Close(ctx context.Context, c Checkout, ifMatch string) (Book, int, error) {
	var archived int
	b, err := s.update(ctx, c, ifMatch, func(b *Book) error {
		if len(b.Notes) == 0 {
			return fmt.Errorf("%w: there are no notes to close", ErrValidation)
		}
		archived = len(b.Notes)
		b.Rounds = append(b.Rounds, Round{Round: b.Round, ClosedAt: s.now().UTC(), Notes: b.Notes})
		b.Round++
		b.Notes = []Note{}
		return nil
	})
	return b, archived, err
}

// List reads the notes and finds their lines again in the files. It writes nothing.
// With archived it keeps the closed rounds.
func (s *NoteStore) List(ctx context.Context, c Checkout, archived bool) (Book, error) {
	file, err := s.path(ctx, c)
	if err != nil {
		return Book{}, err
	}
	var b Book
	if _, statErr := os.Stat(filepath.Dir(file)); statErr == nil {
		if b, err = s.loadShared(ctx, file); err != nil {
			return Book{}, err
		}
	}
	b = s.adopt(b, c)
	s.reanchorAll(ctx, c, &b)
	if !archived {
		b.Rounds = nil
	}
	return b, nil
}

// Kind and Signature make NoteStore an events.Source. A write of a second process changes the signature.
func (s *NoteStore) Kind() string { return EventKind }

// Signature gives the revision and the time of the notes file of a worktree. Without a file it gives "".
func (s *NoteStore) Signature(ctx context.Context, worktree string) (string, error) {
	if worktree == "" {
		return "", nil
	}
	c, err := s.resolve(ctx, worktree)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(c.Path); err != nil {
		return "gone", nil //nolint:nilerr // a folder that is gone is a state, not a failure
	}
	file, err := s.path(ctx, c)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", file, err)
	}
	b, err := s.load(file)
	if err != nil {
		return "", err
	}
	return b.Revision + "|" + strconv.FormatInt(info.ModTime().UnixNano(), 10), nil
}

// path gives the notes file of c: main.json for the main checkout, else wt-<git admin name>.json.
// The admin name is the name of `<common>/worktrees/<name>`. It is unique in the repo.
func (s *NoteStore) path(ctx context.Context, c Checkout) (string, error) {
	common, err := s.git.CommonDir(ctx, c.Path)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(common, "arbor", "notes")
	if c.Main {
		return filepath.Join(dir, "main.json"), nil
	}
	gitDir, err := s.git.GitDir(ctx, c.Path)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-"+filepath.Base(gitDir)+".json"), nil
}

// loadShared reads a notes file under a shared lock.
func (s *NoteStore) loadShared(ctx context.Context, file string) (Book, error) {
	unlock, err := lockFile(ctx, file+".lock", true)
	if err != nil {
		return Book{}, err
	}
	b, err := s.load(file)
	if uerr := unlock(); err == nil && uerr != nil {
		err = fmt.Errorf("unlock %s: %w", file, uerr)
	}
	return b, err
}

// load reads a notes file. A missing file gives an empty book.
func (s *NoteStore) load(file string) (Book, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return Book{}, nil
	}
	if err != nil {
		return Book{}, fmt.Errorf("read %s: %w", file, err)
	}
	var fb fileBook
	if err := json.Unmarshal(data, &fb); err != nil {
		return Book{}, fmt.Errorf("read %s: %w", file, err)
	}
	return fb.Book, nil
}

// adopt makes b the book of c. A book of an older worktree with the same name moves to the archive.
func (s *NoteStore) adopt(b Book, c Checkout) Book {
	if b.Revision == "" {
		b.Revision = "0"
	}
	if b.Round == 0 {
		b.Round = 1
	}
	if b.WorktreePath != "" && b.WorktreePath != c.Path {
		if len(b.Notes) > 0 {
			b.Rounds = append(b.Rounds, Round{Round: b.Round, ClosedAt: s.now().UTC(), Notes: b.Notes})
			b.Round++
		}
		b.Notes = nil
	}
	b.Worktree, b.WorktreePath, b.Branch = c.ID, c.Path, c.Branch
	b.Notes = nonNil(b.Notes)
	return b
}

// update runs fn on the book under the write lock, and saves the book with the next revision.
func (s *NoteStore) update(ctx context.Context, c Checkout, ifMatch string, fn func(b *Book) error) (Book, error) {
	file, err := s.path(ctx, c)
	if err != nil {
		return Book{}, err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return Book{}, fmt.Errorf("make %s: %w", filepath.Dir(file), err)
	}
	unlock, err := lockFile(ctx, file+".lock", false)
	if err != nil {
		return Book{}, err
	}
	b, err := s.save(file, c, ifMatch, fn)
	if uerr := unlock(); err == nil && uerr != nil {
		err = fmt.Errorf("unlock %s: %w", file, uerr)
	}
	if err != nil {
		return Book{}, err
	}
	s.pub.Publish(events.Event{Kind: EventKind, Worktree: c.ID})
	return b, nil
}

// save is the part of update that holds the lock.
func (s *NoteStore) save(file string, c Checkout, ifMatch string, fn func(b *Book) error) (Book, error) {
	b, err := s.load(file)
	if err != nil {
		return Book{}, err
	}
	b = s.adopt(b, c)
	if ifMatch != "" && ifMatch != b.Revision {
		return Book{}, fmt.Errorf("%w: the notes are at revision %s, not %s", ErrConflict, b.Revision, ifMatch)
	}
	if err := fn(&b); err != nil {
		return Book{}, err
	}
	rev, err := strconv.Atoi(b.Revision)
	if err != nil {
		return Book{}, fmt.Errorf("read %s: bad revision %q", file, b.Revision)
	}
	b.Revision = strconv.Itoa(rev + 1)
	data, err := json.MarshalIndent(fileBook{Schema: schemaVersion, Book: b}, "", "  ")
	if err != nil {
		return Book{}, fmt.Errorf("encode %s: %w", file, err)
	}
	if err := writeAtomic(file, append(data, '\n')); err != nil {
		return Book{}, err
	}
	return b, nil
}

// anchor reads the lines of a line note or a symbol note with a line, and sets Code and Hash.
// A file note only checks that the path is good.
func (s *NoteStore) anchor(ctx context.Context, c Checkout, a *Anchor) error {
	switch {
	case a.Target == OnFile:
		f, err := s.read(ctx, c, a.Path, SideNew)
		if errors.Is(err, files.ErrNotFound) {
			f, err = s.read(ctx, c, a.Path, SideOld) // a deleted file
		}
		if err == nil {
			a.Path = f.Path
		}
		return err
	case a.Line == 0:
		return nil
	}
	f, err := s.read(ctx, c, a.Path, a.Side)
	if err != nil {
		return err
	}
	if f.Binary || f.TooLarge {
		return fmt.Errorf("%w: %s is a binary or a large file", ErrValidation, f.Path)
	}
	lines := splitLines(f.Text)
	if a.EndLine > len(lines) {
		return fmt.Errorf("%w: line %d is past the end of %s (%d lines)", ErrValidation, a.EndLine, f.Path, len(lines))
	}
	block := lines[a.Line-1 : a.EndLine]
	a.Path, a.Code, a.Hash = f.Path, strings.Join(block, "\n"), blockHash(block)
	return nil
}

// read reads a file from the disk (side new) or at the merge base (side old).
func (s *NoteStore) read(ctx context.Context, c Checkout, path, side string) (files.File, error) {
	co := files.Checkout{Dir: c.Path, Main: c.Main}
	if side == SideOld {
		b, err := s.files.Base(ctx, co, c.Base, "")
		if err != nil {
			return files.File{}, err
		}
		co.Ref = b.MergeBase
	}
	return s.files.Read(ctx, co, path)
}

// lines gives the lines of a text file. A file that is not text gives nil.
func (s *NoteStore) lines(ctx context.Context, c Checkout, path, side string) ([]string, error) {
	f, err := s.read(ctx, c, path, side)
	if err != nil || f.Binary || f.TooLarge {
		return nil, err
	}
	return splitLines(f.Text), nil
}

// reanchorAll sets the current lines of the notes. It reads each file one time.
func (s *NoteStore) reanchorAll(ctx context.Context, c Checkout, b *Book) {
	type key struct{ path, side string }
	cache := map[key][]string{}
	for i, n := range b.Notes {
		if !n.anchored() {
			continue
		}
		k := key{n.Path, n.Side}
		lines, ok := cache[k]
		if !ok {
			var err error
			if lines, err = s.lines(ctx, c, n.Path, n.Side); err != nil {
				s.log.Debug("read for reanchor failed", "path", n.Path, "err", err)
			}
			cache[k] = lines
		}
		b.Notes[i] = reanchor(n, lines)
	}
}

// anchored tells if the note has lines to find again.
func (n Note) anchored() bool {
	return n.Line > 0 && n.Hash != ""
}

// normalize checks the input and sets the defaults.
func (n *NewNote) normalize() error {
	if n.Kind.rank() < 0 {
		return fmt.Errorf("%w: kind %q", ErrValidation, n.Kind)
	}
	if err := checkText(n.Text); err != nil {
		return err
	}
	if n.Target == "" {
		switch {
		case n.Path != "" && n.Line > 0:
			n.Target = OnLine
		case n.Path != "":
			n.Target = OnFile
		default:
			n.Target = OnChange
		}
	}
	if err := n.checkTarget(); err != nil {
		return err
	}
	return n.normalizeLines()
}

// checkTarget checks that the note has what its target needs.
func (n *NewNote) checkTarget() error {
	switch n.Target {
	case OnLine, OnFile:
		if n.Path == "" {
			return fmt.Errorf("%w: a %s note needs a path", ErrValidation, n.Target)
		}
	case OnSymbol:
		if n.Symbol == "" {
			return fmt.Errorf("%w: a symbol note needs a symbol", ErrValidation)
		}
		if n.Line > 0 && n.Path == "" {
			return fmt.Errorf("%w: a line needs a path", ErrValidation)
		}
	case OnChange:
		n.Path, n.Symbol = "", ""
	default:
		return fmt.Errorf("%w: target %q", ErrValidation, n.Target)
	}
	return nil
}

// normalizeLines checks the lines and the side. Only a note with lines keeps them.
func (n *NewNote) normalizeLines() error {
	hasLines := n.Target == OnLine || (n.Target == OnSymbol && n.Line > 0)
	if !hasLines {
		n.Line, n.EndLine, n.Side = 0, 0, ""
		return nil
	}
	if n.Side == "" {
		n.Side = SideNew
	}
	if n.Side != SideNew && n.Side != SideOld {
		return fmt.Errorf("%w: side %q", ErrValidation, n.Side)
	}
	if n.Line < 1 {
		return fmt.Errorf("%w: line must be 1 or more", ErrValidation)
	}
	if n.EndLine == 0 {
		n.EndLine = n.Line
	}
	if n.EndLine < n.Line {
		return fmt.Errorf("%w: end_line %d is before line %d", ErrValidation, n.EndLine, n.Line)
	}
	return nil
}

func checkText(text string) error {
	switch {
	case strings.TrimSpace(text) == "":
		return fmt.Errorf("%w: the text is empty", ErrValidation)
	case utf8.RuneCountInString(text) > maxTextRunes:
		return fmt.Errorf("%w: the text is over %d characters", ErrValidation, maxTextRunes)
	}
	return nil
}

// reanchor finds the lines of a note again in lines. A note that has no lines to match stays as it is.
// An empty or missing file gives nil lines.
func reanchor(n Note, lines []string) Note {
	n.CurrentLine, n.CurrentEndLine, n.Outdated = 0, 0, false
	if !n.anchored() {
		return n
	}
	k := max(n.EndLine-n.Line+1, 1)
	start := n.Line - 1
	if start+k <= len(lines) && blockHash(lines[start:start+k]) == n.Hash {
		n.CurrentLine, n.CurrentEndLine = n.Line, n.Line+k-1
		return n
	}
	first := strings.TrimRight(strings.SplitN(n.Code, "\n", 2)[0], " \t\r")
	best := -1
	for i := 0; i+k <= len(lines); i++ {
		if strings.TrimRight(lines[i], " \t\r") != first || blockHash(lines[i:i+k]) != n.Hash {
			continue
		}
		if best < 0 || abs(i-start) < abs(best-start) {
			best = i
		}
	}
	if best < 0 {
		n.Outdated = true
		return n
	}
	n.CurrentLine, n.CurrentEndLine = best+1, best+k
	return n
}

// blockHash gives the first 16 hex digits of the hash of the lines, without trailing white space.
func blockHash(lines []string) string {
	trimmed := make([]string, len(lines))
	for i, l := range lines {
		trimmed[i] = strings.TrimRight(l, " \t\r")
	}
	sum := sha256.Sum256([]byte(strings.Join(trimmed, "\n")))
	return hex.EncodeToString(sum[:])[:hashLen]
}

// splitLines splits text at newlines. A final newline does not make an empty last line.
func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func newID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("make a note id: %w", err)
	}
	return "n_" + hex.EncodeToString(b[:]), nil
}

// writeAtomic writes a temporary file, syncs it and renames it over file.
func writeAtomic(file string, data []byte) error {
	tmp := file + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, file); err != nil {
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
