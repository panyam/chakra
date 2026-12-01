package wordprob

import (
	"fmt"
	"strconv"
	"strings"
)

// evaluate works out an arithmetic expression: numbers with optional
// decimals, + - * /, unary minus and parentheses, with the usual
// precedence. Commas in numbers are dropped, and × and ÷ count as * and /.
// Anything else is refused, so the tool runs arithmetic and nothing more.
func evaluate(expr string) (float64, error) {
	r := strings.NewReplacer(",", "", "×", "*", "÷", "/")
	p := &arith{s: r.Replace(expr)}
	v, err := p.sum()
	if err != nil {
		return 0, err
	}
	p.space()
	if p.i < len(p.s) {
		return 0, fmt.Errorf("unexpected %q at %d", p.s[p.i:], p.i)
	}
	return v, nil
}

// arith is a recursive-descent parser over s, at position i.
type arith struct {
	s string
	i int
}

func (p *arith) space() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
}

func (p *arith) peek() byte {
	p.space()
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

// sum is term (("+"|"-") term)*.
func (p *arith) sum() (float64, error) {
	v, err := p.term()
	if err != nil {
		return 0, err
	}
	for {
		op := p.peek()
		if op != '+' && op != '-' {
			return v, nil
		}
		p.i++
		w, err := p.term()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			v += w
		} else {
			v -= w
		}
	}
}

// term is factor (("*"|"/") factor)*.
func (p *arith) term() (float64, error) {
	v, err := p.factor()
	if err != nil {
		return 0, err
	}
	for {
		op := p.peek()
		if op != '*' && op != '/' {
			return v, nil
		}
		p.i++
		w, err := p.factor()
		if err != nil {
			return 0, err
		}
		if op == '*' {
			v *= w
		} else {
			if w == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			v /= w
		}
	}
}

// factor is "-" factor, "(" sum ")", or a number.
func (p *arith) factor() (float64, error) {
	switch c := p.peek(); {
	case c == '-':
		p.i++
		v, err := p.factor()
		return -v, err
	case c == '(':
		p.i++
		v, err := p.sum()
		if err != nil {
			return 0, err
		}
		if p.peek() != ')' {
			return 0, fmt.Errorf("missing ) at %d", p.i)
		}
		p.i++
		return v, nil
	case c >= '0' && c <= '9' || c == '.':
		start := p.i
		for p.i < len(p.s) && (p.s[p.i] >= '0' && p.s[p.i] <= '9' || p.s[p.i] == '.') {
			p.i++
		}
		return strconv.ParseFloat(p.s[start:p.i], 64)
	case c == 0:
		return 0, fmt.Errorf("the expression ends early")
	default:
		return 0, fmt.Errorf("unexpected %q at %d", p.s[p.i:], p.i)
	}
}
