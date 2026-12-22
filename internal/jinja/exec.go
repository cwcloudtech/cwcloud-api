package jinja

import (
	"slices"
	"strings"
)

type signal int

const (
	sigNone signal = iota
	sigBreak
	sigContinue
)

// scope holds the variables of a frame.
type scope struct {
	vars   map[string]any
	parent *scope
}

func (s *scope) child() *scope { return &scope{map[string]any{}, s} }

func (s *scope) find(name string) (any, bool) {
	for ; s != nil; s = s.parent {
		if v, ok := s.vars[name]; ok {
			return v, true
		}
	}
	return nil, false
}

// run is the state shared by the frames of a rendering.
type run struct {
	o       Options
	depth   int
	globals *scope
	loading []string
}

// page is a template being rendered, with those that it extends.
type page struct {
	top    *scope
	blocks map[string][]*blockStmt
	parent *template
}

type frame struct {
	*run
	*page
	scope *scope
	out   *strings.Builder
	auto  bool // autoescape
	level bool // top level of the template
}

func (f frame) with(s *scope) *frame {
	f.scope, f.level = s, false
	return &f
}

func (f *frame) inner() *frame { return f.with(f.scope.child()) }

func (f *frame) enter() func() {
	if f.depth++; f.depth > 6000 {
		raise("RecursionError", "maximum recursion depth exceeded")
	}
	return func() { f.depth-- }
}

func (f *frame) write(v any) {
	if f.auto {
		f.out.WriteString(string(escape(v)))
	} else {
		f.out.WriteString(str(v))
	}
	if f.out.Len() > maxSize {
		raise("MemoryError", "")
	}
}

// capture renders the statements apart.
func (f *frame) capture(body []stmt) string {
	var b strings.Builder
	g := *f
	g.out = &b
	if sig := g.exec(body); sig != sigNone {
		raise("SyntaxError", "'break' or 'continue' outside loop")
	}
	return b.String()
}

func (f *frame) safe(s string) any {
	if f.auto {
		return Markup(s)
	}
	return s
}

func (f *frame) exec(body []stmt) signal {
	defer f.enter()()
	for _, s := range body {
		if f.level && f.parent != nil {
			switch s.(type) { // the output of a template which extends another one is dropped
			case *textStmt, *outStmt, *blockStmt, *includeStmt:
				continue
			}
		}
		if sig := s.exec(f); sig != sigNone {
			return sig
		}
	}
	return sigNone
}

func (f *frame) undefined(name any) *undef { return &undef{name: name, strict: f.o.StrictUndefined} }

func (f *frame) missing(hint string) *undef { return &undef{hint: hint, strict: f.o.StrictUndefined} }

func (f *frame) noAttr(obj, name any) *undef {
	return &undef{obj: obj, hasObj: true, name: name, strict: f.o.StrictUndefined}
}

func (f *frame) assign(target expr, v any) {
	switch t := target.(type) {
	case *nameExpr:
		f.scope.vars[t.name] = v
	case *nsRef:
		ns, ok := (&nameExpr{t.name}).eval(f).(*namespace)
		if !ok {
			raise("TemplateRuntimeError", "cannot assign attribute on non-namespace object")
		}
		ns.d.set(t.attr, v)
	case *seqExpr:
		vals := collectUnpack(v)
		if len(vals) > len(t.items) {
			raise(valueError, "too many values to unpack (expected %d, got %d)", len(t.items), len(vals))
		}
		if len(vals) < len(t.items) {
			raise(valueError, "not enough values to unpack (expected %d, got %d)", len(t.items), len(vals))
		}
		for i, x := range t.items {
			f.assign(x, vals[i])
		}
	}
}

func collectUnpack(v any) []any {
	if iterate(v) == nil {
		raise(typeError, "cannot unpack non-iterable %s object", shortType(v))
	}
	return collect(v)
}

func (s *textStmt) exec(f *frame) signal { f.out.WriteString(s.text); return sigNone }
func (s *outStmt) exec(f *frame) signal  { f.write(s.val.eval(f)); return sigNone }
func (s *exprStmt) exec(f *frame) signal { s.val.eval(f); return sigNone }
func (s jumpStmt) exec(*frame) signal    { return signal(s) }

func (s *setStmt) exec(f *frame) signal {
	f.assign(s.target, s.val.eval(f))
	return sigNone
}

func (s *setBlock) exec(f *frame) signal {
	v := f.safe(f.inner().capture(s.body))
	if s.filter != nil {
		v = applyFilters(f, s.filter, v)
	}
	if f.auto {
		v = escape(v)
	}
	f.assign(s.target, v)
	return sigNone
}

// applyFilters gives the value to the innermost filter of the chain.
func applyFilters(f *frame, e expr, v any) any {
	fe := e.(*filterExpr)
	if fe.arg != nil {
		v = applyFilters(f, fe.arg, v)
	}
	return fe.apply(f, v)
}

func (s *filterStmt) exec(f *frame) signal {
	f.write(applyFilters(f, s.filter, f.safe(f.inner().capture(s.body))))
	return sigNone
}

func (s *ifStmt) exec(f *frame) signal {
	for i, t := range s.tests {
		if truth(t.eval(f)) {
			return f.exec(s.bodies[i])
		}
	}
	return f.exec(s.orElse)
}

func (s *withStmt) exec(f *frame) signal {
	g := f.inner()
	for i, t := range s.targets {
		g.assign(t, s.vals[i].eval(f))
	}
	return g.exec(s.body)
}

func (s *autoStmt) exec(f *frame) signal {
	v := truth(s.val.eval(f))
	g := f.inner()
	g.auto = v
	return g.exec(s.body)
}

type loop struct {
	src      any
	pull     func() (any, bool)
	size     int64 // -1 until it's known
	index0   int64
	depth0   int64
	after    []any // the item read ahead, if any
	ended    bool
	cur, bef any
	changed  *tuple
	recurse  func(v any, depth int64) any
	f        *frame
}

func (l *loop) peek() (any, bool) {
	if len(l.after) == 0 && !l.ended {
		if v, ok := l.pull(); ok {
			l.after = []any{v}
		} else {
			l.ended = true
		}
	}
	if len(l.after) > 0 {
		return l.after[0], true
	}
	return nil, false
}

func (l *loop) next() (any, bool) {
	v, ok := l.peek()
	if !ok {
		return nil, false
	}
	l.after = nil
	l.index0++
	l.bef, l.cur = l.cur, v
	return v, true
}

func (l *loop) length() int64 {
	if l.size < 0 {
		if n, ok := length(l.src); ok {
			l.size = n
			return n
		}
		var rest []any
		for {
			v, ok := l.pull()
			if !ok {
				break
			}
			rest = append(rest, v)
		}
		l.size = int64(len(rest)+len(l.after)) + l.index0 + 1
		l.pull = iterate(&tuple{v: rest})
		l.ended = false
	}
	return l.size
}

func (l *loop) attr(name string) (any, bool) {
	switch name {
	case "index":
		return l.index0 + 1, true
	case "index0":
		return l.index0, true
	case "revindex":
		return l.length() - l.index0, true
	case "revindex0":
		return l.length() - l.index0 - 1, true
	case "first":
		return l.index0 == 0, true
	case "last":
		_, more := l.peek()
		return !more, true
	case "length":
		return l.length(), true
	case "depth":
		return l.depth0 + 1, true
	case "depth0":
		return l.depth0, true
	case "previtem":
		if l.index0 == 0 {
			return l.f.missing("there is no previous item"), true
		}
		return l.bef, true
	case "nextitem":
		if v, ok := l.peek(); ok {
			return v, true
		}
		return l.f.missing("there is no next item"), true
	case "cycle":
		return &fn{"cycle", func(_ *frame, args []any, _ *dict) any {
			if len(args) == 0 {
				raise(typeError, "no items for cycling given")
			}
			return args[l.index0%int64(len(args))]
		}}, true
	case "changed":
		return &fn{"changed", func(_ *frame, args []any, _ *dict) any {
			v := &tuple{v: args}
			if l.changed != nil && equal(l.changed, v) {
				return false
			}
			l.changed = v
			return true
		}}, true
	}
	return nil, false
}

func (s *forStmt) exec(f *frame) signal {
	if s.recursive {
		var b strings.Builder
		g := *f
		g.out = &b
		s.loop(&g, s.iter.eval(f), 0)
		f.write(f.safe(b.String()))
		return sigNone
	}
	s.loop(f, s.iter.eval(f), 0)
	return sigNone
}

func (s *forStmt) loop(f *frame, src any, depth int64) {
	defer f.enter()()
	pull := mustIter(src)
	if s.test != nil {
		all := pull
		pull = func() (any, bool) {
			for {
				v, ok := all()
				if !ok {
					return nil, false
				}
				g := f.inner()
				g.assign(s.target, v)
				if truth(s.test.eval(g)) {
					return v, true
				}
			}
		}
		src = nil
	}
	l := &loop{src: src, pull: pull, size: -1, index0: -1, depth0: depth, f: f}
	if s.recursive {
		l.recurse = func(v any, depth int64) any {
			var b strings.Builder
			g := *f
			g.out = &b
			s.loop(&g, v, depth)
			return f.safe(b.String())
		}
	}
	empty := true
	for {
		v, ok := l.next()
		if !ok {
			break
		}
		empty = false
		g := f.inner()
		g.scope.vars["loop"] = l
		g.assign(s.target, v)
		if g.exec(s.body) == sigBreak {
			break
		}
	}
	if empty {
		f.inner().exec(s.orElse)
	}
}

type macro struct {
	def *macroStmt
	f   *frame // where it's defined
}

func (s *macroStmt) exec(f *frame) signal {
	f.scope.vars[s.name] = &macro{s, f}
	return sigNone
}

func (m *macro) call(f *frame, args []any, kw *dict) any {
	d := m.def
	g := m.f.inner()
	rest := kw.copy()
	vals := make([]any, len(d.args))
	set := make([]bool, len(d.args))
	hasCaller := slices.Contains(d.args, "caller")
	for i, name := range d.args {
		if i < len(args) {
			vals[i], set[i] = args[i], true
		} else if v, ok := rest.get(name); ok {
			vals[i], set[i] = v, true
			rest.del(name)
		}
	}
	if d.caller && !hasCaller {
		c, _ := rest.get("caller")
		rest.del("caller")
		if c == nil {
			c = f.missing("No caller defined")
		}
		g.scope.vars["caller"] = c
	}
	if d.kwargs {
		g.scope.vars["kwargs"] = rest
	} else if len(rest.o) > 0 {
		if _, ok := rest.get("caller"); ok {
			raise(typeError, "macro %s was invoked with two values for the special caller argument. This is most likely a bug.", repr(d.name))
		}
		raise(typeError, "macro %s takes no keyword argument %s", repr(d.name), repr(rest.o[0].k))
	}
	if d.varargs {
		g.scope.vars["varargs"] = &tuple{v: args[min(len(args), len(d.args)):]}
	} else if len(args) > len(d.args) {
		raise(typeError, "macro %s takes not more than %d argument(s)", repr(d.name), len(d.args))
	}
	for i, name := range d.args {
		if !set[i] {
			if j := i - (len(d.args) - len(d.defaults)); j >= 0 {
				vals[i] = d.defaults[j].eval(g)
			} else {
				vals[i] = f.missing("parameter " + repr(name) + " was not provided")
			}
		}
		g.scope.vars[name] = vals[i]
	}
	return f.safe(g.capture(d.body))
}

func (s *callStmt) exec(f *frame) signal {
	c := s.call
	args, kw := c.callArgs.eval(f)
	kw.set("caller", &macro{s.macro, f})
	f.write(call(f, c.fn.eval(f), args, kw))
	return sigNone
}

func (s *blockStmt) exec(f *frame) signal {
	sc := f.top
	if s.scoped {
		sc = f.scope
	}
	f.block(s.name, 0, sc.child(), f.out)
	return sigNone
}

func (f *frame) block(name string, i int, sc *scope, out *strings.Builder) {
	b := f.blocks[name][i]
	if b.required && i == 0 {
		raise("TemplateRuntimeError", "Required block %s not found", repr(name))
	}
	g := f.with(sc)
	g.out = out
	sc.vars["super"] = &fn{"super", func(h *frame, _ []any, _ *dict) any {
		if i+1 >= len(f.blocks[name]) {
			raise(undefinedError, "there is no parent block called %s.", repr(name))
		}
		var b strings.Builder
		f.block(name, i+1, sc.parent.child(), &b)
		return h.safe(b.String())
	}}
	g.exec(b.body)
}

// render runs a template, then the one that it extends.
func (r *run) render(t *template, top *scope, out *strings.Builder) {
	pg := &page{top: top, blocks: map[string][]*blockStmt{}}
	self := newDict()
	top.vars["self"] = &namespace{self}
	for t != nil {
		for name, b := range t.blocks {
			pg.blocks[name] = append(pg.blocks[name], b)
		}
		pg.parent = nil
		f := &frame{run: r, page: pg, scope: top, out: out, auto: r.o.Autoescape, level: true}
		for name := range pg.blocks {
			self.set(name, &fn{name, func(g *frame, _ []any, _ *dict) any {
				var b strings.Builder
				f.block(name, 0, top.child(), &b)
				return g.safe(b.String())
			}})
		}
		if f.exec(t.body) != sigNone {
			raise("SyntaxError", "'break' or 'continue' outside loop")
		}
		t = pg.parent
	}
}

// load reads another template, by name or the first which exists of a list.
func (f *frame) load(v any) *template {
	if u, ok := v.(*undef); ok {
		u.fail()
	}
	names := []any{v}
	if l, kind := items(v); kind != "" {
		names = l
	}
	if f.o.Loader == nil {
		raise(typeError, "no loader for this environment specified")
	}
	for _, n := range names {
		if src, err := f.o.Loader(str(n)); err == nil {
			if f.depth++; f.depth > 6000 {
				raise("RecursionError", "maximum recursion depth exceeded")
			}
			return parse(src, f.o)
		}
	}
	raise("TemplateNotFound", "%s", str(names[len(names)-1]))
	return nil
}

func (s *extendsStmt) exec(f *frame) signal {
	if f.parent != nil {
		raise("TemplateRuntimeError", "extended multiple times")
	}
	f.page.parent = f.load(s.tpl.eval(f))
	return sigNone
}

func (s *includeStmt) exec(f *frame) signal {
	defer f.enter()()
	name := s.tpl.eval(f)
	t := func() (t *template) {
		if s.ignore {
			defer func() {
				if e, ok := recover().(*Error); ok && e.Class != "TemplateNotFound" {
					panic(e)
				}
			}()
		}
		return f.load(name)
	}()
	if t == nil {
		return sigNone
	}
	parent := f.globals
	if s.withCtx {
		parent = f.scope
	}
	f.run.render(t, parent.child(), f.out)
	return sigNone
}

func (s *importStmt) exec(f *frame) signal {
	defer f.enter()()
	t := f.load(s.tpl.eval(f))
	parent := f.globals
	if s.withCtx {
		parent = f.scope
	}
	top := parent.child()
	var out strings.Builder
	f.run.render(t, top, &out)
	if s.target != "" {
		d := newDict()
		for k, v := range top.vars {
			if !strings.HasPrefix(k, "_") && k != "self" {
				d.set(k, v)
			}
		}
		f.scope.vars[s.target] = &module{d, f.safe(out.String())}
		return sigNone
	}
	for _, n := range s.names {
		v, ok := top.vars[n[0]]
		if !ok {
			v = f.missing("the template " + repr(str(s.tpl.eval(f))) + " does not export the requested name " + repr(n[0]))
		}
		f.scope.vars[n[1]] = v
	}
	return sigNone
}

// module is an imported template.
type module struct {
	d    *dict
	body any
}

func (e *constExpr) eval(*frame) any { return e.val }
func (e *nsRef) eval(f *frame) any   { return f.attr((&nameExpr{e.name}).eval(f), e.attr) }

func (e *nameExpr) eval(f *frame) any {
	if v, ok := f.scope.find(e.name); ok {
		return v
	}
	return f.undefined(e.name)
}

func evalAll(f *frame, l []expr) []any {
	out := make([]any, len(l))
	for i, x := range l {
		out[i] = x.eval(f)
	}
	return out
}

func (e *seqExpr) eval(f *frame) any {
	defer f.enter()()
	if v := evalAll(f, e.items); e.list {
		return newList(v)
	} else {
		return &tuple{v: v}
	}
}

func (e *dictExpr) eval(f *frame) any {
	d := newDict()
	for i, k := range e.keys {
		d.set(k.eval(f), e.vals[i].eval(f))
	}
	return d
}

func (e *attrExpr) eval(f *frame) any { return f.attr(e.obj.eval(f), e.name) }
func (e *itemExpr) eval(f *frame) any {
	defer f.enter()()
	obj := e.obj.eval(f)
	if s, ok := e.key.(*sliceExpr); ok {
		var p [3]any
		for i, x := range s.parts {
			if x != nil {
				p[i] = x.eval(f)
			}
		}
		if v, ok := slice(obj, p); ok {
			return v
		}
		return f.noAttr(obj, "slice")
	}
	return f.item(obj, e.key.eval(f))
}

func (e *sliceExpr) eval(*frame) any { raise(typeError, "unhashable type: 'slice'"); return nil }

func (e *unaryExpr) eval(f *frame) any {
	defer f.enter()()
	v := e.arg.eval(f)
	if e.op == "not" {
		return !truth(v)
	}
	if u, ok := v.(*undef); ok {
		u.fail()
	}
	if x, ok := v.(float64); ok {
		if e.op == "-" {
			return -x
		}
		return x
	}
	if _, ok := integer(v); !ok {
		raise(typeError, "bad operand type for unary %s: '%s'", e.op, shortType(v))
	}
	return arith(e.op, int64(0), v)
}

func (e *binExpr) eval(f *frame) any {
	defer f.enter()()
	l := e.l.eval(f)
	return arith(e.op, l, e.r.eval(f))
}

func (e *boolExpr) eval(f *frame) any {
	defer f.enter()()
	if l := e.l.eval(f); truth(l) == e.or {
		return l
	}
	return e.r.eval(f)
}

func (e *condExpr) eval(f *frame) any {
	if truth(e.test.eval(f)) {
		return e.yes.eval(f)
	}
	if e.no == nil {
		// never a strict one, like jinja2
		return &undef{hint: "the inline if-expression evaluated to false and no else section was defined."}
	}
	return e.no.eval(f)
}

func (e *concatExpr) eval(f *frame) any {
	vals := evalAll(f, e.items)
	markup := f.auto && slices.ContainsFunc(vals, isMarkup)
	var b strings.Builder
	for _, v := range vals {
		if markup {
			b.WriteString(string(escape(v)))
		} else {
			b.WriteString(str(v))
		}
	}
	if markup {
		return Markup(b.String())
	}
	return b.String()
}

func (e *cmpExpr) eval(f *frame) any {
	l := e.first.eval(f)
	for i, op := range e.ops {
		r := e.rest[i].eval(f)
		var ok bool
		switch op {
		case "==":
			ok = equal(l, r)
		case "!=":
			ok = !equal(l, r)
		case "in":
			ok = contains(r, l)
		case "not in":
			ok = !contains(r, l)
		default:
			ok = compare(op, l, r)
		}
		if !ok {
			return false
		}
		l = r
	}
	return true
}

func (c *callArgs) eval(f *frame) ([]any, *dict) {
	args, kw := evalAll(f, c.args), newDict()
	for _, k := range c.kwargs {
		kw.set(k.name, k.val.eval(f))
	}
	if c.dyn != nil {
		args = append(args, collect(c.dyn.eval(f))...)
	}
	if c.dkw != nil {
		d, ok := c.dkw.eval(f).(*dict)
		if !ok {
			raise(typeError, "argument after ** must be a mapping")
		}
		for _, e := range d.o {
			if _, dup := kw.get(e.k); dup {
				raise(typeError, "got multiple values for keyword argument %s", repr(e.k))
			}
			kw.set(e.k, e.v)
		}
	}
	return args, kw
}

func (e *callExpr) eval(f *frame) any {
	defer f.enter()()
	callee := e.fn.eval(f)
	args, kw := e.callArgs.eval(f)
	return call(f, callee, args, kw)
}

func call(f *frame, callee any, args []any, kw *dict) any {
	defer f.enter()()
	switch t := callee.(type) {
	case *fn:
		return t.call(f, args, kw)
	case *macro:
		return t.call(f, args, kw)
	case *loop:
		if t.recurse == nil {
			raise(typeError, "The loop must have the 'recursive' marker to be called recursively.")
		}
		return t.recurse(one("loop", args), t.depth0+1)
	case *undef:
		t.fail()
	}
	raise(typeError, "'%s' object is not callable", shortType(callee))
	return nil
}

func one(name string, args []any) any {
	if len(args) != 1 {
		raise(typeError, "%s() takes exactly one argument (%d given)", name, len(args))
	}
	return args[0]
}

func (e *filterExpr) eval(f *frame) any {
	defer f.enter()()
	return e.apply(f, e.arg.eval(f))
}

func (e *filterExpr) apply(f *frame, v any) any {
	args, kw := e.callArgs.eval(f)
	return callFilter(f, e.name, v, args, kw)
}

func (e *testExpr) eval(f *frame) any {
	v := e.arg.eval(f)
	args, kw := e.callArgs.eval(f)
	return callTest(f, e.name, v, args, kw)
}

// attr is obj.name: the attribute, else the item.
func (f *frame) attr(obj any, name string) any {
	if v, ok := getAttr(f, obj, name); ok {
		return v
	}
	if u, ok := obj.(*undef); ok {
		u.fail()
	}
	if d, ok := obj.(*dict); ok {
		if v, ok := d.get(name); ok {
			return v
		}
	}
	return f.noAttr(obj, name)
}

// item is obj[key]: the item, else the attribute.
func (f *frame) item(obj, key any) any {
	switch t := obj.(type) {
	case *undef:
		t.fail()
	case *dict:
		if v, ok := t.get(key); ok {
			return v
		}
	case *list, *tuple, string, Markup, rng:
		if b, ok := integer(key); ok && b.IsInt64() {
			n, i := mustLen(obj), b.Int64()
			if i < 0 {
				i += n
			}
			if i >= 0 && i < n {
				return at(obj, i)
			}
		}
	}
	if s, ok := text(key); ok {
		if v, ok := getAttr(f, obj, s); ok {
			return v
		}
	}
	return f.noAttr(obj, key)
}

func at(obj any, i int64) any {
	if r, ok := obj.(rng); ok {
		return r.start + i*r.step
	}
	if l, kind := items(obj); kind != "" {
		return l[i]
	}
	s, _ := text(obj)
	return like(obj, string([]rune(s)[i]))
}

func getAttr(f *frame, obj any, name string) (any, bool) {
	switch t := obj.(type) {
	case *loop:
		return t.attr(name)
	case *namespace:
		return t.d.get(name)
	case *module:
		return t.d.get(name)
	case *object:
		return t.field(name)
	case *macro:
		switch name {
		case "name":
			return t.def.name, true
		case "arguments":
			l := &tuple{}
			for _, a := range t.def.args {
				l.v = append(l.v, a)
			}
			return l, true
		case "catch_kwargs":
			return t.def.kwargs, true
		case "catch_varargs":
			return t.def.varargs, true
		case "caller":
			return t.def.caller, true
		}
		return nil, false
	case *tuple:
		if i := slices.Index(t.names, name); i >= 0 {
			return t.v[i], true
		}
	case *undef:
		return nil, false
	}
	if name == "__class__" {
		d := newDict()
		d.set("__name__", shortType(obj))
		return &namespace{d}, true
	}
	return method(obj, name)
}

// slice is obj[start:stop:step].
func slice(obj any, p [3]any) (any, bool) {
	n, ok := length(obj)
	_, isDict := obj.(*dict)
	if _, isLoop := obj.(*loop); !ok || isDict || isLoop {
		return nil, false
	}
	step := int64(1)
	if p[2] != nil {
		if step = toInt(p[2]); step == 0 {
			raise(valueError, "slice step cannot be zero")
		}
	}
	bound := func(v any, def int64) int64 {
		if v == nil {
			return def
		}
		i, low, high := toInt(v), int64(0), n
		if step < 0 {
			low, high = -1, n-1
		}
		if i < 0 {
			i += n
		}
		return min(max(i, low), high)
	}
	start, stop := bound(p[0], 0), bound(p[1], n)
	if step < 0 {
		start, stop = bound(p[0], n-1), bound(p[1], -1)
	}
	r := rng{start, stop, step}
	if s, ok := obj.(rng); ok {
		return rng{s.start + start*s.step, s.start + stop*s.step, s.step * step}, true
	}
	if s, ok := text(obj); ok {
		in := []rune(s)
		out := make([]rune, 0, r.len())
		for i := range r.len() {
			out = append(out, in[start+i*step])
		}
		return like(obj, string(out)), true
	}
	in, kind := items(obj)
	if kind == "" {
		return nil, false
	}
	out := make([]any, 0, r.len())
	for i := range r.len() {
		out = append(out, in[start+i*step])
	}
	if kind == "tuple" {
		return &tuple{v: out}, true
	}
	return newList(out), true
}
