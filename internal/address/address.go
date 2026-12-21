// Package address parses, builds and resolves Arbor page addresses.
package address

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// View names the kind of page that an address shows.
type View string

const (
	ViewWorkspaces View = "workspaces"
	ViewFolder     View = "folder"
	ViewCode       View = "code"
	ViewBlob       View = "blob"
	ViewCommit     View = "commit"
	ViewDiff       View = "diff"
	ViewCompare    View = "compare"
	ViewChanges    View = "changes"
	ViewMap        View = "map"
	ViewFlow       View = "flow"
	ViewScan       View = "scan"
	ViewClean      View = "clean"
)

// Side names one side of a diff: the new side or the old side.
type Side string

const (
	SideNew Side = "new"
	SideOld Side = "old"
)

// Lines is the line, the end line and the side of an address hash.
type Lines struct {
	Line, End int
	Side      Side
}

// Address is the parsed form of an address, before any disk or git check.
type Address struct {
	Path   string
	View   View
	Rest   string
	Lines  Lines
	Query  url.Values
	Suffix bool
	Legacy bool
}

var (
	ErrBadAddress     = errors.New("address: bad address")
	ErrNotInWorkspace = errors.New("address: not in a workspace")
	ErrUnknownRev     = errors.New("address: unknown revision")
	ErrNotWorktree    = errors.New("address: not a git worktree")
	splitRe           = regexp.MustCompile(`^(.+):(\d+)(?:-(\d+))?$`)
	hashRe            = regexp.MustCompile(`^([LO])(\d+)(?:-([LO])(\d+))?$`)
)

// Error carries the message for a person and a sentinel kind.
type Error struct {
	Kind error
	Msg  string
}

func (e *Error) Error() string {
	return e.Msg
}

func (e *Error) Unwrap() error {
	return e.Kind
}

// Parse reads an address URL, a path address or an absolute local path. It does not touch the disk.
func Parse(raw, home string) (Address, error) {
	escPath, rawQuery, frag, err := splitRaw(raw)
	if err != nil {
		return Address{}, err
	}
	a := Address{Query: url.Values{}}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return Address{}, badAddress("The query of the address is not valid.")
	}
	a.Query = q
	if frag != "" {
		lines, err := parseHash(frag)
		if err != nil {
			return Address{}, err
		}
		a.Lines = lines
	}
	if escPath == "" || escPath == "/" {
		a.Path = "/"
		a.View = ViewWorkspaces
		a.Legacy = q.Has("wt")
		return a, nil
	}
	pre, post, hasView := strings.Cut(escPath, "/-/")
	segs, err := unescapePath(pre, home)
	if err != nil {
		return Address{}, err
	}
	if hasView {
		if err := parseView(&a, post); err != nil {
			return Address{}, err
		}
		a.Path = joinPath(segs)
		return a, nil
	}
	last := segs[len(segs)-1]
	if base, lines, ok := SplitLines(last); ok {
		segs[len(segs)-1] = base
		a.Lines = lines
		a.Suffix = true
	}
	a.Path = joinPath(segs)
	return a, nil
}

// SplitLines splits a path that ends in :LINE or :LINE-END.
func SplitLines(p string) (string, Lines, bool) {
	m := splitRe.FindStringSubmatch(p)
	if m == nil {
		return p, Lines{}, false
	}
	line, err := strconv.Atoi(m[2])
	if err != nil {
		return p, Lines{}, false
	}
	end := 0
	if m[3] != "" {
		end, _ = strconv.Atoi(m[3]) //nolint:errcheck // the pattern allows only digits
	}
	return m[1], Lines{Line: line, End: end}, true
}

// Hash gives the hash of the lines, or "" when there is no line.
func (l Lines) Hash() string {
	if l.Line <= 0 {
		return ""
	}
	prefix := "L"
	if l.Side == SideOld {
		prefix = "O"
	}
	s := "#" + prefix + strconv.Itoa(l.Line)
	if l.End > 0 {
		s += "-" + prefix + strconv.Itoa(l.End)
	}
	return s
}

func badAddress(msg string) error {
	return &Error{Kind: ErrBadAddress, Msg: msg}
}

func splitRaw(raw string) (escPath, rawQuery, frag string, err error) {
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, parseErr := url.Parse(raw)
		if parseErr != nil {
			return "", "", "", badAddress("The address is not a valid URL.")
		}
		return u.EscapedPath(), u.RawQuery, u.Fragment, nil
	}
	if !strings.HasPrefix(raw, "/") {
		return "", "", "", badAddress("Give an absolute path.")
	}
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw, frag = raw[:i], raw[i+1:]
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw, rawQuery = raw[:i], raw[i+1:]
	}
	return raw, rawQuery, frag, nil
}

func unescapePath(esc, home string) ([]string, error) {
	if !strings.HasPrefix(esc, "/") {
		return nil, badAddress("Give an absolute path.")
	}
	if esc == "/~" || strings.HasPrefix(esc, "/~/") {
		rest := strings.TrimPrefix(esc, "/~")
		switch {
		case home != "":
			esc = strings.TrimRight(home, "/") + rest
		case rest == "":
			esc = "/"
		default:
			esc = rest
		}
	}
	parts := strings.Split(esc, "/")
	segs := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		s, err := url.PathUnescape(part)
		if err != nil {
			return nil, badAddress("The address has a bad escape.")
		}
		switch s {
		case "..":
			return nil, badAddress("The address has a .. segment.")
		case ".":
			continue
		}
		segs = append(segs, s)
	}
	return segs, nil
}

func joinPath(segs []string) string {
	if len(segs) == 0 {
		return "/"
	}
	return "/" + strings.Join(segs, "/")
}

func parseView(a *Address, post string) error {
	viewEsc, rest, _ := strings.Cut(post, "/")
	if rest != "" {
		if err := checkRest(rest); err != nil {
			return err
		}
	}
	if base, lines, ok := SplitLines(rest); ok {
		rest = base
		a.Lines = lines
		a.Suffix = true
	}
	a.Rest = rest
	view := View(viewEsc)
	if !validView(view) {
		return badAddress(fmt.Sprintf("The view %q is not known.", viewEsc))
	}
	a.View = view
	switch view {
	case ViewBlob, ViewCommit:
		if rest == "" || strings.HasPrefix(rest, "/") {
			return badAddress("The address needs a revision.")
		}
	case ViewCompare:
		base, head, ok := strings.Cut(rest, "...")
		if !ok || base == "" || head == "" {
			return badAddress("The compare needs BASE...HEAD.")
		}
	case ViewMap, ViewFlow, ViewScan, ViewClean:
		if rest != "" {
			return badAddress("This view takes no path.")
		}
	}
	return nil
}

func validView(v View) bool {
	switch v {
	case ViewBlob, ViewCommit, ViewDiff, ViewCompare, ViewChanges, ViewMap, ViewFlow, ViewScan, ViewClean:
		return true
	}
	return false
}

func checkRest(rest string) error {
	for _, part := range strings.Split(rest, "/") {
		if part == "" {
			continue
		}
		s, err := url.PathUnescape(part)
		if err != nil {
			return badAddress("The address has a bad escape.")
		}
		if s == ".." {
			return badAddress("The address has a .. segment.")
		}
	}
	return nil
}

func parseHash(frag string) (Lines, error) {
	m := hashRe.FindStringSubmatch(frag)
	if m == nil {
		return Lines{}, badAddress("The hash must be #L or #O with a line.")
	}
	line, err := strconv.Atoi(m[2])
	if err != nil || line <= 0 {
		return Lines{}, badAddress("The line in the hash is not valid.")
	}
	l := Lines{Line: line}
	if m[1] == "O" {
		l.Side = SideOld
	}
	if m[4] != "" {
		end, endErr := strconv.Atoi(m[4])
		if endErr != nil || end <= 0 {
			return Lines{}, badAddress("The line in the hash is not valid.")
		}
		l.End = end
	}
	return l, nil
}
