package jinja

import (
	"slices"
	"strings"
)

type (
	expr interface{ eval(f *frame) any }
	stmt interface{ exec(f *frame) signal }

	signature struct {
		args     []string
		defaults []expr // of the last args
	}
	keyword struct {
		name string
		val  expr
	}
	callArgs struct {
		args     []expr
		kwargs   []keyword
		dyn, dkw expr
	}

	constExpr struct{ val any }
	nameExpr  struct{ name string }
	nsRef     struct{ name, attr string }
	seqExpr   struct {
		items []expr
		list  bool
	}
	dictExpr struct{ keys, vals []expr }
	attrExpr struct {
		obj  expr
		name string
	}
	itemExpr  struct{ obj, key expr }
	sliceExpr struct{ parts [3]expr }
	callExpr  struct {
		fn expr
		callArgs
	}
	filterExpr struct {
		arg  expr // nil for a block
		name string
		callArgs
	}
	testExpr struct {
		arg  expr
		name string
		callArgs
	}
	unaryExpr struct {
		op  string
		arg expr
	}
	binExpr struct {
		op   string
		l, r expr
	}
	boolExpr struct {
		or   bool
		l, r expr
	}
	concatExpr struct{ items []expr }
	condExpr   struct{ test, yes, no expr }
	cmpExpr    struct {
		first expr
		ops   []string
		rest  []expr
	}

	textStmt struct{ text string }
	outStmt  struct{ val expr }
	setStmt  struct{ target, val expr }
	setBlock struct {
		target expr
		filter expr
		body   []stmt
	}
	forStmt struct {
		target, iter, test expr
		body, orElse       []stmt
		recursive          bool
	}
	ifStmt struct {
		tests  []expr
		bodies [][]stmt
		orElse []stmt
	}
	withStmt struct {
		targets, vals []expr
		body          []stmt
	}
	autoStmt struct {
		val  expr
		body []stmt
	}
	macroStmt struct {
		name string
		signature
		body                    []stmt
		caller, kwargs, varargs bool
	}
	callStmt struct {
		macro *macroStmt
		call  *callExpr
	}
	filterStmt struct {
		filter expr
		body   []stmt
	}
	blockStmt struct {
		name             string
		scoped, required bool
		body             []stmt
	}
	extendsStmt struct{ tpl expr }
	includeStmt struct {
		tpl             expr
		ignore, withCtx bool
	}
	importStmt struct {
		tpl     expr
		target  string
		names   [][2]string
		withCtx bool
	}
	exprStmt struct{ val expr }
	jumpStmt signal
)

const maxDepth = 400 // of the nested expressions and tags

type parser struct {
	toks    []token
	pos     int
	o       Options
	soft    bool // in a condition, the unknown filters are errors only when they run
	unknown []string
	tags    []string
	depth   int
	loops   int // the nested ones
	blocks  map[string]*blockStmt
	macro   *macroStmt // the innermost one, which gets varargs, kwargs and caller
}

type template struct {
	body   []stmt
	blocks map[string]*blockStmt
}

func parse(src string, o Options) *template {
	p := &parser{toks: tokenize(src, o), o: o, blocks: map[string]*blockStmt{}}
	body := p.statements()
	if len(p.unknown) > 0 {
		raise("TemplateAssertionError", "%s", p.unknown[0])
	}
	return &template{body, p.blocks}
}

func (p *parser) cur() token  { return p.toks[p.pos] }
func (p *parser) look() token { return p.toks[min(p.pos+1, len(p.toks)-1)] }
func (p *parser) next() token {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}
func (p *parser) isName(names ...string) bool {
	return p.cur().kind == "name" && slices.Contains(names, p.cur().text)
}
func (p *parser) skip(kind string) bool {
	if p.cur().kind == kind {
		p.next()
		return true
	}
	return false
}
func (p *parser) skipName(name string) bool {
	if p.isName(name) {
		p.next()
		return true
	}
	return false
}
func (p *parser) expect(kind string) token {
	if t := p.cur(); t.kind != kind {
		if t.kind == "eof" {
			raise(syntaxError, "unexpected end of template, expected %s.", repr(token{kind: kind, text: kind}.String()))
		}
		raise(syntaxError, "expected token %s, got %s", repr(token{kind: kind, text: kind}.String()), repr(t.String()))
	}
	return p.next()
}
func (p *parser) expectName(name string) {
	if !p.skipName(name) {
		raise(syntaxError, "expected token %s, got %s", repr(name), repr(p.cur().String()))
	}
}
func (p *parser) enter() func() {
	if p.depth++; p.depth > maxDepth {
		raise("RecursionError", "maximum recursion depth exceeded")
	}
	return func() { p.depth-- }
}

// statements reads the body of a tag until one of the end tags, which is the
// current token.
func (p *parser) statements(ends ...string) []stmt {
	defer p.enter()()
	var body []stmt
	for {
		t := p.next()
		switch t.kind {
		case "data":
			body = append(body, &textStmt{t.text})
		case "variable_begin":
			body = append(body, &outStmt{p.tuple(true)})
			p.expect("variable_end")
		case "block_begin":
			if p.isName(ends...) {
				return body
			}
			body = append(body, p.statement(ends)...)
			p.expect("block_end")
		default:
			if len(ends) > 0 {
				p.failTag("", ends)
			}
			return body
		}
	}
}

func (p *parser) failTag(name string, ends []string) {
	msg := "Unexpected end of template."
	if name != "" {
		msg = "Encountered unknown tag " + repr(name) + "."
	}
	if len(ends) > 0 {
		q := make([]string, len(ends))
		for i, e := range ends {
			q[i] = repr(e)
		}
		msg += " Jinja was looking for the following tags: " + strings.Join(q, " or ") + "."
	}
	if len(p.tags) > 0 {
		msg += " The innermost block that needs to be closed is " + repr(p.tags[len(p.tags)-1]) + "."
	}
	raise(syntaxError, "%s", msg)
}

// body reads the statements of a tag, whose frame is a new one unless soft.
func (p *parser) body(soft bool, ends ...string) []stmt {
	p.skip(":")
	p.expect("block_end")
	old := p.soft
	p.soft = soft
	defer func() { p.soft = old }()
	return p.statements(ends...)
}

// closed is body for the tags with one end, which is read.
func (p *parser) closed(end string) []stmt {
	b := p.body(false, end)
	p.next()
	return b
}

func (p *parser) statement(ends []string) []stmt {
	t := p.cur()
	if t.kind != "name" {
		raise(syntaxError, "tag name expected")
	}
	p.tags = append(p.tags, t.text)
	defer func() { p.tags = p.tags[:len(p.tags)-1] }()
	one := func(s stmt) []stmt { return []stmt{s} }
	p.next()
	switch t.text {
	case "for":
		p.loops++
		defer func() { p.loops-- }()
		s := &forStmt{target: p.target("in")}
		p.expectName("in")
		s.iter = p.tuple(false, "recursive")
		if p.skipName("if") {
			s.test = p.expression()
		}
		s.recursive = p.skipName("recursive")
		s.body = p.body(false, "endfor", "else")
		if p.next().text == "else" {
			s.orElse = p.closed("endfor")
		}
		return one(s)
	case "if":
		s := &ifStmt{}
		old := p.soft
		p.soft = true
		defer func() { p.soft = old }()
		for {
			s.tests = append(s.tests, p.tuple(false))
			s.bodies = append(s.bodies, p.body(true, "elif", "else", "endif"))
			switch p.next().text {
			case "elif":
				continue
			case "else":
				s.orElse = p.body(true, "endif")
				p.next()
			}
			return one(s)
		}
	case "set":
		target := p.target("")
		if p.skip("=") {
			return one(&setStmt{target, p.tuple(true)})
		}
		var filter expr
		if p.cur().kind == "|" {
			filter = p.filters(nil, false)
		}
		return one(&setBlock{target, filter, p.closed("endset")})
	case "with":
		s := &withStmt{}
		for p.cur().kind != "block_end" {
			if len(s.targets) > 0 {
				p.expect(",")
			}
			s.targets = append(s.targets, p.target(""))
			p.expect("=")
			s.vals = append(s.vals, p.expression())
		}
		s.body = p.closed("endwith")
		return one(s)
	case "autoescape":
		v := p.expression()
		return one(&autoStmt{v, p.closed("endautoescape")})
	case "macro":
		m := &macroStmt{name: p.ident()}
		p.signature(&m.signature)
		p.macroBody(m, "endmacro")
		return one(m)
	case "call":
		m := &macroStmt{name: "caller"}
		if p.cur().kind == "(" {
			p.signature(&m.signature)
		}
		c, ok := p.expression().(*callExpr)
		if !ok {
			raise(syntaxError, "expected call")
		}
		p.macroBody(m, "endcall")
		return one(&callStmt{m, c})
	case "filter":
		f := p.filters(nil, true)
		return one(&filterStmt{f, p.closed("endfilter")})
	case "print":
		var out []stmt
		for p.cur().kind != "block_end" {
			if len(out) > 0 {
				p.expect(",")
			}
			out = append(out, &outStmt{p.expression()})
		}
		return out
	case "block":
		b := &blockStmt{name: p.expect("name").text}
		b.scoped = p.skipName("scoped")
		b.required = p.skipName("required")
		if p.cur().kind == "-" {
			raise(syntaxError, "Block names in Jinja have to be valid Python identifiers and may not contain hyphens, use an underscore instead.")
		}
		if p.blocks[b.name] != nil {
			raise("TemplateAssertionError", "block %s defined twice", repr(b.name))
		}
		p.blocks[b.name] = b
		b.body = p.closed("endblock")
		if b.required {
			for _, s := range b.body {
				if t, ok := s.(*textStmt); !ok || strings.TrimFunc(t.text, isSpace) != "" {
					raise(syntaxError, "Required blocks can only contain comments or whitespace")
				}
			}
		}
		p.skipName(b.name)
		return one(b)
	case "extends":
		return one(&extendsStmt{p.expression()})
	case "include":
		s := &includeStmt{tpl: p.expression(), withCtx: true}
		if p.isName("ignore") && p.look().text == "missing" {
			p.pos += 2
			s.ignore = true
		}
		p.importContext(&s.withCtx)
		return one(s)
	case "import":
		s := &importStmt{tpl: p.expression()}
		p.expectName("as")
		s.target = p.ident()
		p.importContext(&s.withCtx)
		return one(s)
	case "from":
		s := &importStmt{tpl: p.expression()}
		p.expectName("import")
		for {
			if len(s.names) > 0 {
				p.expect(",")
			}
			if p.importContext(&s.withCtx) {
				break
			}
			name := p.ident()
			if strings.HasPrefix(name, "_") {
				raise("TemplateAssertionError", "names starting with an underline can not be imported")
			}
			alias := name
			if p.skipName("as") {
				alias = p.ident()
			}
			s.names = append(s.names, [2]string{name, alias})
			if p.importContext(&s.withCtx) || p.cur().kind != "," {
				break
			}
		}
		return one(s)
	}
	if p.o.Extensions {
		switch t.text {
		case "do":
			return one(&exprStmt{p.tuple(true)})
		case "break":
			return one(jumpStmt(sigBreak))
		case "continue":
			return one(jumpStmt(sigContinue))
		}
	}
	p.tags = p.tags[:len(p.tags)-1]
	defer func() { p.tags = append(p.tags, "") }()
	p.failTag(t.text, ends)
	return nil
}

func (p *parser) importContext(with *bool) bool {
	if p.isName("with", "without") && p.look().kind == "name" && p.look().text == "context" {
		*with = p.next().text == "with"
		p.next()
		return true
	}
	return false
}

// ident is a name which can be assigned.
func (p *parser) ident() string {
	n := p.expect("name").text
	checkAssign(n)
	return n
}

func checkAssign(n string) {
	switch n {
	case "true", "false", "none", "True", "False", "None":
		raise(syntaxError, "can't assign to %s", repr(strings.ToLower("const")))
	}
}

func (p *parser) signature(s *signature) {
	p.expect("(")
	for p.cur().kind != ")" {
		if len(s.args) > 0 {
			p.expect(",")
		}
		s.args = append(s.args, p.ident())
		if p.skip("=") {
			s.defaults = append(s.defaults, p.expression())
		} else if len(s.defaults) > 0 {
			raise(syntaxError, "non-default argument follows default argument")
		}
	}
	p.next()
}

func (p *parser) macroBody(m *macroStmt, end string) {
	old := p.macro
	p.macro = m
	m.body = p.closed(end)
	if p.macro = old; old != nil {
		old.caller = old.caller || m.caller
		old.kwargs = old.kwargs || m.kwargs
		old.varargs = old.varargs || m.varargs
	}
	if i := slices.Index(m.args, "caller"); i >= 0 && m.caller && i < len(m.args)-len(m.defaults) {
		raise("TemplateAssertionError", "When defining macros or call blocks the special \"caller\" argument must be omitted or be given a default.")
	}
}

// target reads the left side of an assignment.
func (p *parser) target(end string) expr {
	read := func() expr {
		t := p.cur()
		if t.kind == "(" {
			p.next()
			e := p.target(")")
			p.expect(")")
			return e
		}
		if t.kind != "name" {
			if t.kind == "string" || t.kind == "number" {
				raise(syntaxError, "can't assign to 'const'")
			}
			raise(syntaxError, "unexpected %s", repr(t.String()))
		}
		p.next()
		if p.skip(".") {
			return &nsRef{t.text, p.expect("name").text}
		}
		if checkAssign(t.text); t.text == "loop" && p.loops > 0 {
			raise("TemplateAssertionError", "Can't assign to special loop variable in for-loop target")
		}
		return &nameExpr{t.text}
	}
	var items []expr
	isTuple := false
	for {
		if len(items) > 0 {
			p.expect(",")
		}
		if k := p.cur().kind; k == "variable_end" || k == "block_end" || k == ")" || end != "" && p.isName(end) {
			break
		}
		items = append(items, read())
		if p.cur().kind != "," {
			break
		}
		isTuple = true
	}
	if !isTuple {
		if len(items) == 0 {
			raise(syntaxError, "Expected an expression, got %s", repr(p.cur().String()))
		}
		return items[0]
	}
	return &seqExpr{items: items}
}

func (p *parser) expression() expr {
	defer p.enter()()
	mark := len(p.unknown)
	e := p.or()
	for p.skipName("if") {
		c := &condExpr{test: p.or(), yes: e}
		if p.skipName("else") {
			c.no = p.expression()
		}
		e = c
		p.unknown = p.unknown[:mark]
	}
	return e
}

func (p *parser) or() expr {
	l := p.and()
	for p.skipName("or") {
		l = &boolExpr{true, l, p.and()}
	}
	return l
}

func (p *parser) and() expr {
	l := p.not()
	for p.skipName("and") {
		l = &boolExpr{false, l, p.not()}
	}
	return l
}

func (p *parser) not() expr {
	if p.skipName("not") {
		defer p.enter()()
		return &unaryExpr{"not", p.not()}
	}
	first := p.sum()
	var c *cmpExpr
	for {
		op := p.cur().kind
		switch {
		case slices.Contains([]string{"==", "!=", "<", "<=", ">", ">="}, op):
		case p.isName("in"):
			op = "in"
		case p.isName("not") && p.look().kind == "name" && p.look().text == "in":
			p.next()
			op = "not in"
		default:
			if c == nil {
				return first
			}
			return c
		}
		p.next()
		if c == nil {
			c = &cmpExpr{first: first}
		}
		c.ops = append(c.ops, op)
		c.rest = append(c.rest, p.sum())
	}
}

func (p *parser) binary(sub func() expr, ops ...string) expr {
	l := sub()
	for slices.Contains(ops, p.cur().kind) {
		op := p.next().kind
		l = &binExpr{op, l, sub()}
	}
	return l
}

func (p *parser) sum() expr { return p.binary(p.concat, "+", "-") }

func (p *parser) concat() expr {
	items := []expr{p.product()}
	for p.skip("~") {
		items = append(items, p.product())
	}
	if len(items) == 1 {
		return items[0]
	}
	return &concatExpr{items}
}

func (p *parser) product() expr { return p.binary(p.power, "*", "/", "//", "%") }

func (p *parser) power() expr {
	return p.binary(func() expr { return p.unary(true) }, "**")
}

func (p *parser) unary(filters bool) expr {
	var e expr
	if k := p.cur().kind; k == "-" || k == "+" {
		defer p.enter()()
		p.next()
		e = &unaryExpr{k, p.unary(false)}
	} else {
		e = p.primary()
	}
	e = p.postfix(e)
	for filters {
		switch {
		case p.cur().kind == "|":
			e = p.filters(e, false)
		case p.isName("is"):
			e = p.test(e)
		case p.cur().kind == "(":
			p.next()
			e = &callExpr{e, p.callArgs()}
		default:
			return e
		}
	}
	return e
}

func (p *parser) primary() expr {
	t := p.next()
	switch t.kind {
	case "name":
		switch t.text {
		case "true", "True":
			return &constExpr{true}
		case "false", "False":
			return &constExpr{false}
		case "none", "None":
			return &constExpr{nil}
		}
		if m := p.macro; m != nil {
			switch t.text {
			case "caller":
				m.caller = true
			case "kwargs":
				m.kwargs = true
			case "varargs":
				m.varargs = true
			}
		}
		return &nameExpr{t.text}
	case "string":
		s := t.text
		for p.cur().kind == "string" {
			s += p.next().text
		}
		return &constExpr{s}
	case "number":
		return &constExpr{t.val}
	case "(":
		if p.skip(")") {
			return &seqExpr{}
		}
		e := p.tuple(true)
		p.expect(")")
		return e
	case "[":
		l := &seqExpr{list: true}
		for p.cur().kind != "]" {
			if len(l.items) > 0 {
				p.expect(",")
			}
			if p.cur().kind == "]" {
				break
			}
			l.items = append(l.items, p.expression())
		}
		p.next()
		return l
	case "{":
		d := &dictExpr{}
		for p.cur().kind != "}" {
			if len(d.keys) > 0 {
				p.expect(",")
			}
			if p.cur().kind == "}" {
				break
			}
			d.keys = append(d.keys, p.expression())
			p.expect(":")
			d.vals = append(d.vals, p.expression())
		}
		p.next()
		return d
	}
	raise(syntaxError, "unexpected %s", repr(t.String()))
	return nil
}

func (p *parser) tuple(cond bool, end ...string) expr {
	var items []expr
	isTuple := false
	for {
		if len(items) > 0 {
			p.expect(",")
		}
		if k := p.cur().kind; k == "variable_end" || k == "block_end" || k == ")" || len(end) > 0 && p.isName(end...) {
			break
		}
		if cond {
			items = append(items, p.expression())
		} else {
			items = append(items, p.or())
		}
		if p.cur().kind != "," {
			break
		}
		isTuple = true
	}
	if isTuple {
		return &seqExpr{items: items}
	}
	if len(items) == 0 {
		raise(syntaxError, "Expected an expression, got %s", repr(p.cur().String()))
	}
	return items[0]
}

func (p *parser) postfix(e expr) expr {
	for {
		switch p.cur().kind {
		case ".":
			p.next()
			t := p.next()
			if t.kind == "name" {
				e = &attrExpr{e, t.text}
			} else if _, isFloat := t.val.(float64); t.kind == "number" && !isFloat {
				e = &itemExpr{e, &constExpr{t.val}}
			} else {
				raise(syntaxError, "expected name or number")
			}
		case "[":
			p.next()
			var keys []expr
			for p.cur().kind != "]" {
				if len(keys) > 0 {
					p.expect(",")
				}
				keys = append(keys, p.subscript())
			}
			p.next()
			if len(keys) == 1 {
				e = &itemExpr{e, keys[0]}
			} else {
				e = &itemExpr{e, &seqExpr{items: keys}}
			}
		case "(":
			p.next()
			e = &callExpr{e, p.callArgs()}
		default:
			return e
		}
	}
}

func (p *parser) subscript() expr {
	s := &sliceExpr{}
	for i := range 3 {
		if k := p.cur().kind; k != ":" && k != "]" && k != "," {
			s.parts[i] = p.expression()
		}
		if !p.skip(":") {
			if i == 0 {
				if s.parts[0] == nil {
					return p.expression()
				}
				return s.parts[0]
			}
			break
		}
	}
	return s
}

// callArgs reads the arguments, the parenthesis being read.
func (p *parser) callArgs() (c callArgs) {
	ensure := func(ok bool) {
		if !ok {
			raise(syntaxError, "invalid syntax for function call expression")
		}
	}
	for first := true; p.cur().kind != ")"; first = false {
		if !first {
			p.expect(",")
			if p.cur().kind == ")" {
				break
			}
		}
		switch {
		case p.skip("*"):
			ensure(c.dyn == nil && c.dkw == nil)
			c.dyn = p.expression()
		case p.skip("**"):
			ensure(c.dkw == nil)
			c.dkw = p.expression()
		case p.cur().kind == "name" && p.look().kind == "=":
			ensure(c.dkw == nil)
			name := p.next().text
			p.next()
			c.kwargs = append(c.kwargs, keyword{name, p.expression()})
		default:
			ensure(c.dyn == nil && c.dkw == nil && len(c.kwargs) == 0)
			c.args = append(c.args, p.expression())
		}
	}
	p.next()
	return c
}

func (p *parser) dotted() string {
	name := p.expect("name").text
	for p.skip(".") {
		name += "." + p.expect("name").text
	}
	return name
}

func (p *parser) filters(e expr, inline bool) expr {
	for inline || p.cur().kind == "|" {
		if !inline {
			p.next()
		}
		inline = false
		f := &filterExpr{arg: e, name: p.dotted()}
		if p.skip("(") {
			f.callArgs = p.callArgs()
		}
		if !p.soft && filters[f.name] == nil && p.o.Filters[f.name] == nil {
			p.unknown = append(p.unknown, "No filter named "+repr(f.name)+".")
		}
		e = f
	}
	return e
}

func (p *parser) test(e expr) expr {
	p.next()
	negated := p.skipName("not")
	t := &testExpr{arg: e, name: p.dotted()}
	switch k := p.cur().kind; {
	case p.skip("("):
		t.callArgs = p.callArgs()
	case (k == "name" || k == "string" || k == "number" || k == "[" || k == "{") && !p.isName("else", "or", "and"):
		if p.isName("is") {
			raise(syntaxError, "You cannot chain multiple tests with is")
		}
		t.args = []expr{p.postfix(p.primary())}
	}
	if !p.soft && tests[t.name] == nil {
		p.unknown = append(p.unknown, "No test named "+repr(t.name)+".")
	}
	if negated {
		return &unaryExpr{"not", t}
	}
	return t
}
