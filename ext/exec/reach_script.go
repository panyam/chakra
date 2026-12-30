package exec

import (
	"strings"

	agent "github.com/panyam/chakra"
)

// script looks at a shell script. The rules' splitScript gives up on most
// syntax, since it must never misread a command. This one keeps going. It
// reads every word it can, and says it can't tell when a word's value is only
// known once the script runs, such as "$(cat list)" or "$F".
func (f *reachFinder) script(src string, depth int) {
	sc := &scriptScanner{src: src}
	var argv []string
	redirect := false
	// A subshell's cd ends with it.
	var dirs []string

	endCommand := func() {
		if len(argv) > 0 {
			f.command(argv, depth)
		}
		argv, redirect = nil, false
	}
	for {
		tok, ok := sc.next()
		if sc.unknown != "" {
			f.unknown(sc.unknown)
			sc.unknown = ""
		}
		if !ok {
			break
		}
		switch tok.kind {
		case tokenWord:
			switch {
			case redirect:
				f.word(tok.text, "redirect")
				redirect = false
			case len(argv) == 0 && !tok.quoted && keywords[tok.text]:
				// "if", "do" and the like come before a command.
			default:
				argv = append(argv, tok.text)
			}
		case tokenRedirect:
			redirect = true
		case tokenHeredoc:
			if note := f.heredoc(argv, tok, depth); note != "" {
				f.unknown(note)
			}
		case tokenOpen:
			endCommand()
			dirs = append(dirs, f.dir)
		case tokenClose:
			endCommand()
			if n := len(dirs); n > 0 {
				f.dir, dirs = dirs[n-1], dirs[:n-1]
			}
		case tokenEnd:
			endCommand()
		}
	}
	endCommand()
}

// heredoc looks at the text fed to a command. A shell runs it, and another
// interpreter runs it too, in a language nobody here reads. Any other command
// gets it as plain input.
func (f *reachFinder) heredoc(argv []string, tok token, depth int) string {
	argv = (&reachFinder{roots: f.roots, dir: f.dir}).unwrap(argv)
	if len(argv) == 0 {
		return ""
	}
	name := argv[0]
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if shells[name] {
		if _, ok := shellScript(argv[1:]); !ok && depth < maxNesting {
			f.script(tok.text, depth+1)
		}
	}
	if !tok.quoted && (strings.Contains(tok.text, "$(") || strings.Contains(tok.text, "`")) {
		return "a command's output, known only when it runs"
	}
	return ""
}

var keywords = map[string]bool{
	"if": true, "then": true, "elif": true, "else": true, "fi": true, "while": true, "until": true, "do": true, "done": true, "!": true, "{": true, "}": true,
}

type tokenKind int

const (
	tokenWord     tokenKind = iota
	tokenRedirect           // the next word is a file
	tokenHeredoc            // text is the body, quoted says the shell expands nothing in it
	tokenOpen               // ( or $(
	tokenClose              // )
	tokenEnd                // the end of a command
)

type token struct {
	kind   tokenKind
	text   string
	quoted bool
}

type scriptScanner struct {
	src string
	pos int
	// unknown says why the last token can't be fully read.
	unknown string
	// pending are heredocs whose bodies start after this line.
	pending []heredocTag
	ready   []token
	// nesting counts the "$( )" this script is inside.
	nesting int
}

type heredocTag struct {
	word         string
	quoted, tabs bool
}

const (
	unknownOutput   = "a command's output, known only when it runs"
	unknownVariable = "a variable, known only when it runs"
)

func (s *scriptScanner) next() (token, bool) {
	if len(s.ready) > 0 {
		t := s.ready[0]
		s.ready = s.ready[1:]
		return t, true
	}
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			s.pos++
		case c == '\\' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '\n':
			s.pos += 2
		case c == '\n':
			s.pos++
			if len(s.pending) > 0 {
				s.readHeredocs()
				s.ready = append(s.ready, token{kind: tokenEnd})
				return s.next()
			}
			return token{kind: tokenEnd}, true
		case c == '#':
			for s.pos < len(s.src) && s.src[s.pos] != '\n' {
				s.pos++
			}
		case c == ';' || c == '&' || c == '|':
			if c == '&' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '>' {
				s.pos++
				continue
			}
			s.pos++
			if len(s.pending) > 0 {
				// The heredoc still belongs to the command before this.
				s.readHeredocs()
				s.ready = append(s.ready, token{kind: tokenEnd})
				return s.next()
			}
			return token{kind: tokenEnd}, true
		case c == '(':
			s.pos++
			return token{kind: tokenOpen}, true
		case c == ')' || c == '`':
			s.pos++
			return token{kind: tokenClose}, true
		case c == '<' || c == '>':
			if t, ok := s.redirect(); ok {
				return t, true
			}
		default:
			return s.word()
		}
	}
	if len(s.pending) > 0 {
		s.readHeredocs()
		return s.next()
	}
	return token{}, false
}

// redirect reads an operator that starts with < or >. ok is false when no
// file follows it, as in 2>&1 or <<EOF.
func (s *scriptScanner) redirect() (token, bool) {
	rest := s.src[s.pos:]
	switch {
	case strings.HasPrefix(rest, "<<<"):
		s.pos += 3
		return token{}, false
	case strings.HasPrefix(rest, "<<"):
		s.pos += 2
		tag := heredocTag{}
		if s.pos < len(s.src) && s.src[s.pos] == '-' {
			tag.tabs = true
			s.pos++
		}
		for s.pos < len(s.src) && s.src[s.pos] == ' ' {
			s.pos++
		}
		start := s.pos
		if t, ok := s.word(); ok {
			tag.word = t.text
			tag.quoted = strings.ContainsAny(s.src[start:s.pos], `'"\`)
			s.unknown = ""
			s.pending = append(s.pending, tag)
		}
		return token{}, false
	case strings.HasPrefix(rest, "<(") || strings.HasPrefix(rest, ">("):
		s.pos += 2
		return token{kind: tokenOpen}, true
	}
	s.pos++
	for s.pos < len(s.src) && (s.src[s.pos] == '>' || s.src[s.pos] == '|' || s.src[s.pos] == '&') {
		if s.src[s.pos] == '&' {
			// >&2 copies a descriptor, and >& file writes to a file.
			s.pos++
			if s.pos < len(s.src) && (s.src[s.pos] == '-' || s.src[s.pos] >= '0' && s.src[s.pos] <= '9') {
				s.pos++
				return token{}, false
			}
			break
		}
		s.pos++
	}
	return token{kind: tokenRedirect}, true
}

// readHeredocs reads the bodies that start on the next line.
func (s *scriptScanner) readHeredocs() {
	if i := s.pos - 1; i < 0 || s.src[i] != '\n' {
		// The command goes on after the tag, as in cat <<EOF | sh.
		nl := strings.IndexByte(s.src[s.pos:], '\n')
		if nl < 0 {
			s.pending = nil
			return
		}
		head := s.src[s.pos : s.pos+nl]
		pending := s.pending
		s.pending = nil
		s.pos += nl + 1
		s.bodies(pending)
		s.src = s.src[:s.pos] + head + "\n" + s.src[s.pos:]
		return
	}
	pending := s.pending
	s.pending = nil
	s.bodies(pending)
}

func (s *scriptScanner) bodies(tags []heredocTag) {
	for _, tag := range tags {
		var body strings.Builder
		for s.pos < len(s.src) {
			line, _, _ := strings.Cut(s.src[s.pos:], "\n")
			s.pos = min(s.pos+len(line)+1, len(s.src))
			if tag.tabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == tag.word {
				break
			}
			body.WriteString(line + "\n")
		}
		s.ready = append(s.ready, token{kind: tokenHeredoc, text: body.String(), quoted: tag.quoted})
	}
}

// word reads one shell word with its quotes removed.
func (s *scriptScanner) word() (token, bool) {
	var b strings.Builder
	quoted, brace := false, false
	defer func() {
		text := b.String()
		if brace && (strings.Contains(text, ",") || strings.Contains(text, "..")) {
			s.unknown = "a list in braces"
		}
	}()
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		switch {
		case c == '{':
			brace = true
			b.WriteByte(c)
			s.pos++
		case c == '\'':
			quoted = true
			end := strings.IndexByte(s.src[s.pos+1:], '\'')
			if end < 0 {
				s.unknown = "a quote that never closes"
				s.pos = len(s.src)
				break
			}
			b.WriteString(s.src[s.pos+1 : s.pos+1+end])
			s.pos += end + 2
		case c == '"':
			quoted = true
			s.pos++
			s.doubleQuoted(&b)
		case c == '\\':
			if s.pos+1 < len(s.src) && s.src[s.pos+1] != '\n' {
				b.WriteByte(s.src[s.pos+1])
			}
			s.pos = min(s.pos+2, len(s.src))
		case c == '$':
			if s.dollar(&b) {
				return token{kind: tokenWord, text: b.String(), quoted: quoted}, true
			}
		case c == '`':
			s.unknown = unknownOutput
			s.pos++
			s.ready = append(s.ready, token{kind: tokenOpen})
			return token{kind: tokenWord, text: b.String(), quoted: quoted}, true
		case strings.IndexByte(" \t\r\n;&|()<>", c) >= 0:
			text := b.String()
			if (c == '<' || c == '>') && !quoted && isDigits(text) {
				// 2> and the like: the number is a descriptor.
				return s.next()
			}
			return token{kind: tokenWord, text: text, quoted: quoted}, true
		default:
			b.WriteByte(c)
			s.pos++
		}
	}
	return token{kind: tokenWord, text: b.String(), quoted: quoted}, true
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// doubleQuoted reads up to the closing quote. A command substitution in it is
// scanned as a script of its own.
func (s *scriptScanner) doubleQuoted(b *strings.Builder) {
	for s.pos < len(s.src) {
		switch c := s.src[s.pos]; c {
		case '"':
			s.pos++
			return
		case '\\':
			if s.pos+1 < len(s.src) {
				b.WriteByte(s.src[s.pos+1])
			}
			s.pos = min(s.pos+2, len(s.src))
		case '$':
			if strings.HasPrefix(s.src[s.pos:], "$(") {
				s.unknown = unknownOutput
				s.pos += 2
				start := s.pos
				s.skipParens()
				s.ready = append(s.ready, s.substituted(s.src[start:max(start, s.pos-1)])...)
				continue
			}
			s.dollar(b)
		case '`':
			s.unknown = unknownOutput
			end := strings.IndexByte(s.src[s.pos+1:], '`')
			if end < 0 {
				s.pos = len(s.src)
				return
			}
			s.ready = append(s.ready, s.substituted(s.src[s.pos+1:s.pos+1+end])...)
			s.pos += end + 2
		default:
			b.WriteByte(c)
			s.pos++
		}
	}
	s.unknown = "a quote that never closes"
}

// substituted is the tokens of a script inside double quotes. They follow the
// word they are in, in parentheses of their own. Each level reads its text
// again, so a deep nest would take minutes. Past maxNesting it gives none, and
// the word already counts as unknown.
func (s *scriptScanner) substituted(src string) []token {
	if s.nesting >= maxNesting {
		return nil
	}
	sc := &scriptScanner{src: src, nesting: s.nesting + 1}
	out := []token{{kind: tokenOpen}}
	for {
		t, ok := sc.next()
		if !ok {
			return append(out, token{kind: tokenClose})
		}
		out = append(out, t)
	}
}

// skipParens moves past the ) that closes a $( already read.
func (s *scriptScanner) skipParens() {
	for depth := 1; s.pos < len(s.src) && depth > 0; s.pos++ {
		switch s.src[s.pos] {
		case '(':
			depth++
		case ')':
			depth--
		case '\'':
			if end := strings.IndexByte(s.src[s.pos+1:], '\''); end >= 0 {
				s.pos += end + 1
			}
		}
	}
}

// dollar reads an expansion. $HOME has a known value, and $? and the like name
// no file. Any other is unknown. It returns true when a substitution ends the
// word.
func (s *scriptScanner) dollar(b *strings.Builder) (endsWord bool) {
	rest := s.src[s.pos:]
	switch {
	case strings.HasPrefix(rest, "$(("):
		// Arithmetic gives a number.
		s.pos += 2
		s.skipParens()
		return false
	case strings.HasPrefix(rest, "$("):
		s.unknown = unknownOutput
		s.pos += 2
		s.ready = append(s.ready, token{kind: tokenOpen})
		return true
	case strings.HasPrefix(rest, "$'"):
		// $'\x7e' can spell any path.
		s.unknown = "an escaped string"
		s.pos++
		return false
	}
	name := ""
	if strings.HasPrefix(rest, "${") {
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			end = len(rest) - 1
		}
		name = rest[2:max(2, end)]
		s.pos += end + 1
	} else {
		n := 1
		for n < len(rest) && (rest[n] == '_' || rest[n] >= '0' && rest[n] <= '9' || rest[n] >= 'A' && rest[n] <= 'Z' || rest[n] >= 'a' && rest[n] <= 'z') {
			n++
		}
		if n == 1 && len(rest) > 1 && strings.IndexByte("?#$!", rest[1]) >= 0 {
			s.pos += 2
			b.WriteByte('0')
			return false
		}
		name = rest[1:n]
		s.pos += n
	}
	switch name {
	case "":
		b.WriteByte('$')
	case "HOME":
		b.WriteString(agent.ExpandHome("~"))
	case "PWD":
		b.WriteByte('.')
	default:
		s.unknown = unknownVariable
	}
	return false
}
