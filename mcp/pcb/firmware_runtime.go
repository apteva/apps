package main

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The behavioral Arduino runtime interprets the subset of C++ that board
// bring-up sketches use: typed globals, locals and static locals, #define
// constants, #if/#ifdef, setup/loop and simple user functions, if/else, for,
// while, do, switch, assignments, arithmetic and logic with C++ integer and
// float rules, String values, and the Arduino calls in builtin. Anything
// else (arrays, structs, pointers, unknown calls, undefined names) counts as
// unsupported and the run cannot pass. The runtime is deterministic: time
// only advances through delay/delayMicroseconds, and inputs come from
// FirmwareOptions.

const firmwareRuntimeName = "apteva-arduino-behavioral/0.12"

const (
	firmwareMaxStatements  = 200_000
	firmwareMaxWork        = 10_000_000 // evaluated expression nodes
	firmwareMaxNesting     = 200        // nested blocks and statements
	firmwareMaxSerialBytes = 256 * 1024
	firmwareMaxTextBytes   = 64 * 1024
)

var (
	firmwareDefinePattern  = regexp.MustCompile(`^#\s*define\s+([A-Za-z_]\w*)(?:\s+(.*))?$`)
	firmwareFuncPattern    = regexp.MustCompile(`^((?:[A-Za-z_]\w*[\s*&]+)+)([A-Za-z_]\w*)\s*\(([^(){};]*)\)\s*\{`)
	firmwareDefinedPattern = regexp.MustCompile(`\bdefined\s*(?:\(\s*([A-Za-z_]\w*)\s*\)|([A-Za-z_]\w*))`)
	firmwareGPIONumPattern = regexp.MustCompile(`^GPIO_NUM_(\d{1,2})$`)
)

var firmwareConstants = map[string]int64{
	"HIGH": 1, "LOW": 0, "INPUT": 0, "OUTPUT": 1, "INPUT_PULLUP": 2, "INPUT_PULLDOWN": 3, "OUTPUT_OPEN_DRAIN": 4,
	"DHT22": 22, "DHT21": 21, "AM2301": 21, "DHT11": 11, "DEC": 10, "HEX": 16, "OCT": 8, "BIN": 2,
	// ESP32 Arduino core: WiFi status codes, WiFi modes, ADC attenuation.
	"WL_IDLE_STATUS": 0, "WL_NO_SSID_AVAIL": 1, "WL_CONNECTED": 3, "WL_CONNECT_FAILED": 4, "WL_DISCONNECTED": 6,
	"WIFI_OFF": 0, "WIFI_STA": 1, "WIFI_AP": 2, "WIFI_AP_STA": 3,
	"ADC_0db": 0, "ADC_2_5db": 1, "ADC_6db": 2, "ADC_11db": 3,
}

var firmwarePinModes = []string{"INPUT", "OUTPUT", "INPUT_PULLUP", "INPUT_PULLDOWN", "OUTPUT_OPEN_DRAIN"}

type fwStmt struct {
	kind string // simple | block | if | for | while | do | switch | case | break | continue | return
	node *fwNode
	init *fwNode
	post *fwNode
	body []fwStmt
	alt  []fwStmt
}

type fwParam struct {
	name  string
	typ   fwType
	value *fwNode // default argument
}

type fwFunction struct {
	ret    fwType
	params []fwParam
	body   []fwStmt
}

type fwVar struct {
	value fwValue
	unset bool // a local declared without a value
}

type fwSignal int

const (
	fwNone fwSignal = iota
	fwBreak
	fwContinue
	fwReturn
	fwAbort
)

type firmwareRuntimeState struct {
	result  *FirmwareRunResult
	options FirmwareOptions
	avr     bool
	intBits int

	macros    map[string]string
	expanded  int
	pins      map[string]int // PIN_<NET> from the board
	functions map[string]fwFunction
	globals   map[string]*fwVar
	scopes    []map[string]*fwVar // locals of the running function
	statics   map[*fwNode]*fwVar
	returned  fwValue
	depth     int
	work      int
	halted    bool // the sketch stopped: sleep, restart or a failed run

	serialLine  strings.Builder
	serialBytes int
	timeRead    bool
	i2cAddress  int
	i2cBytes    []int
	// I2C read side: bytes queued by Wire.requestFrom, served by Wire.read.
	i2cRead   []int
	i2cCursor map[int]int
	wifiBegun bool
	ledcPins  map[int]string
	adcBits   int
}

func runFirmwareLab(def *Definition, options FirmwareOptions) (*FirmwareRunResult, error) {
	if strings.TrimSpace(options.Source) == "" {
		return nil, fmt.Errorf("firmware source required")
	}
	if len(options.Source) > maxFirmwareSourceBytes {
		return nil, fmt.Errorf("firmware source exceeds %d bytes", maxFirmwareSourceBytes)
	}
	if options.Language == "" {
		options.Language = "arduino"
	}
	if strings.ToLower(options.Language) != "arduino" && strings.ToLower(options.Language) != "cpp" {
		return nil, fmt.Errorf("the firmware lab supports Arduino-compatible C++")
	}
	if options.Board == "" {
		options.Board = inferFirmwareBoard(def)
	}
	if options.Iterations <= 0 {
		options.Iterations = 1
	}
	if options.Iterations > 100 {
		return nil, fmt.Errorf("iterations must not exceed 100")
	}
	sensors := map[string]float64{"temperature": 23.5, "temperature_c": 23.5, "humidity": 45, "humidity_percent": 45}
	for key, value := range options.SensorValues {
		sensors[strings.ToLower(key)] = value
	}
	options.SensorValues = sensors
	result := &FirmwareRunResult{Schema: firmwareSchema, Engine: engineVersion, Status: "passed", Language: "arduino", Board: options.Board, Runtime: firmwareRuntimeName, Iterations: options.Iterations, SerialOutput: []string{}, PinModes: map[string]string{}, PinStates: map[string]string{}, I2CTransactions: []I2CTransaction{}, Variables: map[string]float64{}, Warnings: []string{}}
	_, _, _, devices, _ := compileSimulationModel(def, nil)
	result.VirtualDevices = devices
	state := &firmwareRuntimeState{
		result: result, options: options, avr: isAVRBoard(options.Board), intBits: 32,
		macros: map[string]string{}, pins: firmwareBoardPins(def), functions: map[string]fwFunction{},
		globals: map[string]*fwVar{}, statics: map[*fwNode]*fwVar{},
		i2cAddress: -1, i2cCursor: map[int]int{}, ledcPins: map[int]string{}, adcBits: firmwareDefaultADCBits(options.Board),
	}
	if state.avr {
		state.intBits = 16
	}
	globals, err := state.loadProgram(stripFirmwareComments(options.Source))
	if err != nil {
		return nil, err
	}
	_, hasSetup := state.functions["setup"]
	_, hasLoop := state.functions["loop"]
	if !hasSetup && !hasLoop {
		return nil, fmt.Errorf("Arduino source must define setup() or loop()")
	}
	state.exec(globals)
	if hasSetup && !state.halted {
		state.call("setup", nil)
	}
	for iteration := 0; iteration < options.Iterations && hasLoop && !state.halted; iteration++ {
		state.call("loop", nil)
	}
	return finishFirmware(state), nil
}

func isAVRBoard(board string) bool {
	board = strings.ToLower(board)
	for _, hint := range []string{":avr:", "atmega", "attiny", "uno", "nano", "mega", "leonardo", "micro"} {
		if strings.Contains(board, hint) {
			return !strings.Contains(board, "esp32") && !strings.Contains(board, "rp2040")
		}
	}
	return false
}

func finishFirmware(state *firmwareRuntimeState) *FirmwareRunResult {
	result := state.result
	if state.serialLine.Len() > 0 {
		result.SerialOutput = append(result.SerialOutput, state.serialLine.String())
	}
	report := func(name string, value fwValue) {
		if value.t.kind != fwInt && value.t.kind != fwFloat {
			return
		}
		number := value.number()
		if math.IsNaN(number) || math.IsInf(number, 0) {
			result.Warnings = appendUnique(result.Warnings, fmt.Sprintf("variable %s ended as %s and is left out of variables", name, arduinoFloat(number, 2)))
			return
		}
		result.Variables[name] = roundFloat(number, 6)
	}
	for node, variable := range state.statics {
		report(node.text, variable.value)
	}
	for name, text := range state.macros {
		if value, err := state.numberLiteral(text); err == nil && text != "" {
			report(name, value)
		}
	}
	for name, variable := range state.globals {
		report(name, variable.value)
	}
	if state.timeRead && result.DurationUS == 0 {
		result.Warnings = appendUnique(result.Warnings, "millis() and micros() stayed at 0: simulated time only advances through delay()")
	}
	sort.Strings(result.Warnings)
	if result.Status == "passed" && result.Unsupported > 0 {
		result.Status = "warning"
	}
	return result
}

// ---- program structure ----

// loadProgram runs the preprocessor, records functions, and returns the
// remaining top-level statements (global declarations) to run before setup().
func (s *firmwareRuntimeState) loadProgram(source string) ([]fwStmt, error) {
	source, err := s.preprocess(source)
	if err != nil {
		return nil, err
	}
	globals := []fwStmt{}
	for i := skipSpace(source, 0); i < len(source); i = skipSpace(source, i) {
		loc := firmwareFuncPattern.FindStringSubmatchIndex(source[i:])
		if loc == nil {
			stmt, next, err := s.parseStatement(source, i, 0)
			if err != nil {
				return nil, err
			}
			if stmt.kind != "" {
				globals = append(globals, stmt)
			}
			i = next
			continue
		}
		name := source[i+loc[4] : i+loc[5]]
		open := i + loc[1] - 1
		end := matchingBracket(source, open)
		if end < 0 {
			return nil, fmt.Errorf("function %s() has an unterminated body", name)
		}
		body, err := s.parseBlock(source[open+1:end], 0)
		if err != nil {
			return nil, fmt.Errorf("%s(): %w", name, err)
		}
		if _, exists := s.functions[name]; exists {
			s.unsupported("function " + name + "() is defined more than once; overloads are not supported")
		}
		s.functions[name] = fwFunction{ret: s.parseType(source[i+loc[2] : i+loc[3]]), params: s.parseParams(source[i+loc[6] : i+loc[7]]), body: body}
		i = end + 1
	}
	return globals, nil
}

// preprocess handles #define and conditional blocks and blanks directives.
func (s *firmwareRuntimeState) preprocess(source string) (string, error) {
	defined := map[string]bool{"ARDUINO": true, "ESP32": false}
	board := strings.ToLower(s.options.Board)
	if strings.HasPrefix(board, "esp32") {
		defined["ESP32"], defined["ARDUINO_ARCH_ESP32"] = true, true
	}
	if s.avr {
		defined["__AVR__"], defined["ARDUINO_ARCH_AVR"] = true, true
	}
	if board == "rp2040" {
		defined["ARDUINO_ARCH_RP2040"] = true
	}
	isDefined := func(name string) bool {
		_, macro := s.macros[name]
		return macro || defined[name]
	}
	// One entry per open #if: whether its branch is active, whether an
	// earlier branch was taken, and whether the enclosing code is active.
	type branch struct{ active, taken, outer bool }
	stack := []branch{}
	active := func() bool { return len(stack) == 0 || stack[len(stack)-1].active }
	lines := strings.Split(strings.ReplaceAll(source, "\\\n", " "), "\n")
	for i, line := range lines {
		text := strings.TrimSpace(line)
		if !strings.HasPrefix(text, "#") {
			if !active() {
				lines[i] = ""
			}
			continue
		}
		lines[i] = ""
		text = "#" + strings.TrimSpace(text[1:])
		word, rest, _ := strings.Cut(text, " ")
		rest = strings.TrimSpace(rest)
		switch word {
		case "#if", "#ifdef", "#ifndef":
			ok := false
			if active() {
				switch word {
				case "#ifdef":
					ok = isDefined(rest)
				case "#ifndef":
					ok = !isDefined(rest)
				default:
					ok = s.condition(rest, isDefined)
				}
			}
			stack = append(stack, branch{active: ok, taken: ok, outer: active()})
		case "#elif", "#else", "#endif":
			if len(stack) == 0 {
				return "", fmt.Errorf("%s without #if", word)
			}
			top := &stack[len(stack)-1]
			switch {
			case word == "#endif":
				stack = stack[:len(stack)-1]
			case !top.outer || top.taken:
				top.active = false
			default:
				top.active = word == "#else" || s.condition(rest, isDefined)
				top.taken = top.active
			}
		case "#define":
			if !active() {
				continue
			}
			// Function-like macros do not match; calls to them count as
			// unsupported where they run.
			if match := firmwareDefinePattern.FindStringSubmatch(text); match != nil {
				s.macros[match[1]] = strings.TrimSpace(match[2])
			}
		case "#undef":
			if active() {
				s.unsupported("unsupported directive: #undef")
			}
		}
	}
	if len(stack) > 0 {
		return "", fmt.Errorf("#if without #endif")
	}
	return strings.Join(lines, "\n"), nil
}

// condition evaluates an #if expression; unknown names are 0, as in C++.
func (s *firmwareRuntimeState) condition(text string, isDefined func(string) bool) bool {
	text = firmwareDefinedPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := firmwareDefinedPattern.FindStringSubmatch(match)
		if isDefined(parts[1] + parts[2]) {
			return "1"
		}
		return "0"
	})
	node := s.parseCode(text, true)
	var constant func(*fwNode) bool
	constant = func(n *fwNode) bool {
		if n.op == "var" {
			value := int64(0)
			if isDefined(n.text) {
				value = 1
			}
			*n = fwNode{op: "num", val: fwIntValue(fwLong, value)}
		}
		if n.op != "num" && n.op != "unary" && n.op != "binary" && n.op != "ternary" {
			return false
		}
		for _, kid := range n.kids {
			if !constant(kid) {
				return false
			}
		}
		return true
	}
	if node == nil || !constant(node) {
		s.unsupported("unsupported #if condition: " + shortLabel(text, 80))
		return false
	}
	return s.truth(s.eval(node))
}

// parseType reads a return or parameter type; unknown types are opaque.
func (s *firmwareRuntimeState) parseType(text string) fwType {
	tokens, err := s.tokenize(text)
	if err == nil {
		tokens, err = s.expandMacros(tokens, nil)
	}
	kept := tokens[:0]
	for _, token := range tokens {
		if token.text != "IRAM_ATTR" && token.text != "ICACHE_RAM_ATTR" {
			kept = append(kept, token)
		}
	}
	p := &fwParser{tokens: kept, state: s}
	if t, ok := p.typeName(); err == nil && ok && p.pos == len(kept) {
		return t
	}
	return fwType{kind: fwObject, opaque: true}
}

func (s *firmwareRuntimeState) parseParams(raw string) []fwParam {
	out := []fwParam{}
	for _, part := range splitFirmwareTopLevel(raw, ',') {
		part = strings.TrimSpace(part)
		if part == "" || part == "void" {
			continue
		}
		declared, value, _ := strings.Cut(part, "=")
		declared = strings.TrimSpace(declared)
		start := len(declared)
		for start > 0 && isFirmwareWordByte(declared[start-1]) {
			start--
		}
		param := fwParam{name: declared[start:], typ: s.parseType(declared[:start]), value: s.parseCode(value, true)}
		out = append(out, param)
	}
	return out
}

// matchingBracket returns the index of the bracket closing the one at open,
// ignoring brackets inside string and character literals.
func matchingBracket(src string, open int) int {
	left, right := src[open], byte('}')
	if left == '(' {
		right = ')'
	}
	depth := 0
	for i := open; i < len(src); i++ {
		switch src[i] {
		case '"', '\'':
			i = skipFirmwareLiteral(src, i)
		case left:
			depth++
		case right:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// skipFirmwareLiteral returns the index of the quote closing the one at i.
func skipFirmwareLiteral(src string, i int) int {
	quote := src[i]
	for i++; i < len(src) && src[i] != quote && src[i] != '\n'; i++ {
		if src[i] == '\\' {
			i++
		}
	}
	return i
}

func (s *firmwareRuntimeState) parseBlock(src string, depth int) ([]fwStmt, error) {
	out := []fwStmt{}
	for i := skipSpace(src, 0); i < len(src); i = skipSpace(src, i) {
		stmt, next, err := s.parseStatement(src, i, depth)
		if err != nil {
			return nil, err
		}
		if stmt.kind != "" {
			out = append(out, stmt)
		}
		i = next
	}
	return out, nil
}

func skipSpace(src string, i int) int {
	for i < len(src) && (src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r') {
		i++
	}
	return i
}

func keywordAt(src string, i int, word string) bool {
	if !strings.HasPrefix(src[i:], word) {
		return false
	}
	end := i + len(word)
	return end >= len(src) || !isFirmwareWordByte(src[end])
}

func (s *firmwareRuntimeState) parseStatement(src string, i, depth int) (fwStmt, int, error) {
	if depth > firmwareMaxNesting {
		return fwStmt{}, 0, fmt.Errorf("statements are nested more than %d levels deep", firmwareMaxNesting)
	}
	i = skipSpace(src, i)
	if i >= len(src) {
		return fwStmt{}, i, nil
	}
	if src[i] == ';' {
		return fwStmt{}, i + 1, nil
	}
	if src[i] == '{' {
		end := matchingBracket(src, i)
		if end < 0 {
			return fwStmt{}, 0, fmt.Errorf("unterminated block")
		}
		body, err := s.parseBlock(src[i+1:end], depth+1)
		return fwStmt{kind: "block", body: body}, end + 1, err
	}
	for _, kw := range []string{"if", "while", "for", "switch"} {
		if !keywordAt(src, i, kw) {
			continue
		}
		header, end, err := parenthesised(src, i+len(kw), kw)
		if err != nil {
			return fwStmt{}, 0, err
		}
		body, next, err := s.parseStatement(src, end+1, depth+1)
		if err != nil {
			return fwStmt{}, 0, err
		}
		stmt := fwStmt{kind: kw, body: []fwStmt{body}}
		if kw == "for" {
			parts := splitFirmwareTopLevel(header, ';')
			if len(parts) != 3 {
				return fwStmt{kind: "simple", node: &fwNode{op: "bad", text: shortLabel("for ("+header+")", 80)}}, next, nil
			}
			stmt.init, stmt.node, stmt.post = s.parseCode(parts[0], false), s.parseCode(parts[1], true), s.parseCode(parts[2], true)
			return stmt, next, nil
		}
		if stmt.node = s.parseCode(header, true); stmt.node == nil {
			return fwStmt{}, 0, fmt.Errorf("%s needs a condition", kw)
		}
		if kw == "switch" && body.kind == "block" {
			stmt.body = body.body
		}
		if kw == "if" {
			k := skipSpace(src, next)
			if keywordAt(src, k, "else") {
				alt, after, err := s.parseStatement(src, k+len("else"), depth+1)
				if err != nil {
					return fwStmt{}, 0, err
				}
				stmt.alt = []fwStmt{alt}
				next = after
			}
		}
		return stmt, next, nil
	}
	if keywordAt(src, i, "do") {
		body, next, err := s.parseStatement(src, i+2, depth+1)
		if err != nil {
			return fwStmt{}, 0, err
		}
		next = skipSpace(src, next)
		if !keywordAt(src, next, "while") {
			return fwStmt{}, 0, fmt.Errorf("do needs a while condition")
		}
		header, end, err := parenthesised(src, next+len("while"), "while")
		if err != nil {
			return fwStmt{}, 0, err
		}
		return fwStmt{kind: "do", node: s.parseCode(header, true), body: []fwStmt{body}}, end + 1, nil
	}
	if keywordAt(src, i, "case") || keywordAt(src, i, "default") {
		for j := i; j < len(src); j++ {
			switch src[j] {
			case '"', '\'':
				j = skipFirmwareLiteral(src, j)
			case ':':
				return fwStmt{kind: "case", node: s.parseCode(strings.TrimPrefix(src[i:j], "case"), true), init: defaultLabel(src[i:j])}, j + 1, nil
			}
		}
		return fwStmt{}, 0, fmt.Errorf("case label without a colon")
	}
	// Simple statement: read to the terminating semicolon. A closing brace
	// ends definitions this runtime does not support, such as methods.
	nested := 0
	for j := i; j < len(src); j++ {
		switch src[j] {
		case '"', '\'':
			j = skipFirmwareLiteral(src, j)
		case '(', '[', '{':
			nested++
		case ')', ']':
			nested--
		case '}':
			nested--
			if next := skipSpace(src, j+1); nested == 0 && (next >= len(src) || !strings.ContainsRune(";,).", rune(src[next]))) {
				return s.simpleStatement(src[i : j+1]), j + 1, nil
			}
		case ';':
			if nested <= 0 {
				return s.simpleStatement(src[i:j]), j + 1, nil
			}
		}
	}
	return s.simpleStatement(src[i:]), len(src), nil
}

// defaultLabel marks the default label of a switch.
func defaultLabel(label string) *fwNode {
	if strings.TrimSpace(label) == "default" {
		return &fwNode{op: "num"}
	}
	return nil
}

func parenthesised(src string, i int, keyword string) (string, int, error) {
	i = skipSpace(src, i)
	if i >= len(src) || src[i] != '(' {
		return "", 0, fmt.Errorf("%s needs a parenthesised condition", keyword)
	}
	end := matchingBracket(src, i)
	if end < 0 {
		return "", 0, fmt.Errorf("unterminated %s condition", keyword)
	}
	return src[i+1 : end], end, nil
}

func (s *firmwareRuntimeState) simpleStatement(text string) fwStmt {
	text = strings.TrimSpace(text)
	switch {
	case text == "break" || text == "continue":
		return fwStmt{kind: text}
	case keywordAt(text, 0, "return"):
		return fwStmt{kind: "return", node: s.parseCode(text[len("return"):], true)}
	}
	node := s.parseCode(text, false)
	if node == nil {
		return fwStmt{}
	}
	return fwStmt{kind: "simple", node: node}
}

func splitFirmwareTopLevel(body string, sep byte) []string {
	out, start, depth := []string{}, 0, 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '"', '\'':
			i = skipFirmwareLiteral(body, i)
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, body[start:i])
				start = i + 1
			}
		}
	}
	return append(out, body[start:])
}

// ---- execution ----

func (s *firmwareRuntimeState) unsupported(what string) {
	s.result.Unsupported++
	if len(s.result.Warnings) < 100 {
		s.result.Warnings = appendUnique(s.result.Warnings, what)
	}
}

func (s *firmwareRuntimeState) fail(why string) {
	s.result.Status = "failed"
	s.result.Warnings = appendUnique(s.result.Warnings, why)
	s.halted = true
}

func (s *firmwareRuntimeState) budget() bool {
	if s.halted {
		return false
	}
	s.result.Statements++
	if s.result.Statements > firmwareMaxStatements {
		s.fail(fmt.Sprintf("statement budget of %d exceeded; the sketch may loop forever without delay()", firmwareMaxStatements))
	}
	return !s.halted
}

// spend bounds the work of long expressions and text, so the time a run may
// take does not depend on how the sketch is written.
func (s *firmwareRuntimeState) spend(amount int) {
	s.work += amount
	if s.work > firmwareMaxWork && !s.halted {
		s.fail("the sketch needs more work than the simulation allows; shorten its loops or expressions")
	}
}

func (s *firmwareRuntimeState) exec(stmts []fwStmt) fwSignal {
	for _, stmt := range stmts {
		if !s.budget() {
			return fwAbort
		}
		sig := s.execStatement(stmt)
		if s.halted {
			return fwAbort
		}
		if sig != fwNone {
			return sig
		}
	}
	return fwNone
}

func (s *firmwareRuntimeState) scoped(run func() fwSignal) fwSignal {
	s.scopes = append(s.scopes, map[string]*fwVar{})
	defer func() { s.scopes = s.scopes[:len(s.scopes)-1] }()
	return run()
}

func (s *firmwareRuntimeState) execStatement(stmt fwStmt) fwSignal {
	switch stmt.kind {
	case "block":
		return s.scoped(func() fwSignal { return s.exec(stmt.body) })
	case "if":
		branch := stmt.alt
		if s.truth(s.eval(stmt.node)) {
			branch = stmt.body
		}
		if s.halted {
			return fwAbort
		}
		return s.scoped(func() fwSignal { return s.exec(branch) })
	case "while", "do", "for":
		return s.scoped(func() fwSignal {
			s.eval(stmt.init)
			for first := true; first && stmt.kind == "do" || stmt.node == nil && stmt.kind == "for" || s.truth(s.eval(stmt.node)); first = false {
				if !s.budget() {
					return fwAbort
				}
				sig := s.scoped(func() fwSignal { return s.exec(stmt.body) })
				if sig == fwBreak {
					break
				}
				if sig == fwReturn || sig == fwAbort {
					return sig
				}
				s.eval(stmt.post)
			}
			return fwNone
		})
	case "switch":
		value := s.eval(stmt.node)
		start := -1
		for i, label := range stmt.body {
			if label.kind != "case" {
				continue
			}
			if label.init != nil {
				if start < 0 {
					start = i
				}
			} else if s.truth(s.operate("==", value, s.eval(label.node))) {
				start = i
				break
			}
		}
		if start < 0 {
			return fwNone
		}
		sig := s.scoped(func() fwSignal { return s.exec(stmt.body[start:]) })
		if sig == fwBreak {
			return fwNone
		}
		return sig
	case "break":
		return fwBreak
	case "continue":
		return fwContinue
	case "return":
		s.returned = fwValue{t: fwType{kind: fwVoid}}
		if stmt.node != nil {
			s.returned = s.eval(stmt.node)
		}
		return fwReturn
	case "simple":
		s.eval(stmt.node)
	}
	return fwNone
}

// call runs a user function in its own scope: it sees its parameters, its
// locals and the globals, never the caller's locals.
func (s *firmwareRuntimeState) call(name string, args []fwValue) fwValue {
	fn := s.functions[name]
	void := fwValue{t: fwType{kind: fwVoid}}
	if s.depth > 32 {
		s.fail("call depth exceeds 32")
		return void
	}
	if len(args) > len(fn.params) {
		s.unsupported("too many arguments for " + name + "()")
	}
	locals := map[string]*fwVar{}
	for i, param := range fn.params {
		var value fwValue
		switch {
		case i < len(args):
			value = args[i]
		case param.value != nil:
			value = s.eval(param.value)
		default:
			s.unsupported("missing argument for " + name + "()")
		}
		if param.typ.ref && param.typ.kind != fwObject {
			s.unsupported("unsupported reference parameter " + param.name + " of " + name + "()")
		}
		locals[param.name] = &fwVar{value: s.convert(value, param.typ)}
	}
	saved := s.scopes
	s.scopes = []map[string]*fwVar{locals}
	s.depth++
	s.returned = void
	s.exec(fn.body)
	s.depth--
	s.scopes = saved
	if fn.ret.kind == fwVoid || s.returned.t.kind == fwVoid || s.halted {
		return void
	}
	return s.convert(s.returned, fn.ret)
}

func (s *firmwareRuntimeState) lookup(name string) *fwVar {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if variable, ok := s.scopes[i][name]; ok {
			return variable
		}
	}
	return s.globals[name]
}

func (s *firmwareRuntimeState) constant(name string) (fwValue, bool) {
	if pin, ok := s.pins[name]; ok {
		return fwIntValue(s.intType(), int64(pin)), true
	}
	if value, ok := firmwareConstants[name]; ok {
		return fwIntValue(s.intType(), value), true
	}
	switch name {
	case "true", "Serial":
		return fwBoolValue(true), true
	case "false":
		return fwBoolValue(false), true
	case "PI", "M_PI":
		return s.toFloat(math.Pi, s.doubleType().bits), true
	case "LED_BUILTIN":
		if pin := firmwareLEDPin(s.options.Board, s.avr); pin >= 0 {
			return fwIntValue(s.intType(), int64(pin)), true
		}
	}
	if index, ok := analogPinIndex(name); ok {
		if pin := s.analogPin(index); pin >= 0 {
			return fwIntValue(s.intType(), int64(pin)), true
		}
	}
	if match := firmwareGPIONumPattern.FindStringSubmatch(name); match != nil {
		pin, _ := strconv.ParseInt(match[1], 10, 64)
		return fwIntValue(s.intType(), pin), true
	}
	return fwValue{}, false
}

func firmwareLEDPin(board string, avr bool) int {
	switch board = strings.ToLower(board); {
	case avr || board == "generic-arduino":
		return 13
	case board == "rp2040":
		return 25
	case board == "esp32":
		return 2
	}
	return -1
}

func analogPinIndex(name string) (int, bool) {
	if len(name) < 2 || len(name) > 3 || name[0] != 'A' {
		return 0, false
	}
	index, err := strconv.Atoi(name[1:])
	return index, err == nil && index >= 0
}

// analogPin is the pin number of A<index> on the selected board, or -1.
func (s *firmwareRuntimeState) analogPin(index int) int {
	switch board := strings.ToLower(s.options.Board); {
	case strings.HasPrefix(board, "esp32s3"):
		return index + 1
	case strings.HasPrefix(board, "esp32c"):
		return index
	case strings.HasPrefix(board, "esp32"):
		if pin, ok := map[int]int{0: 36, 3: 39, 4: 32, 5: 33, 6: 34, 7: 35}[index]; ok {
			return pin
		}
		return -1
	case board == "rp2040":
		return index + 26
	case strings.Contains(board, "mega") && !strings.Contains(board, "atmega328"):
		return index + 54
	}
	return index + 14
}

func (s *firmwareRuntimeState) typeOf(node *fwNode) (fwType, bool) {
	switch node.op {
	case "num":
		return node.val.t, true
	case "cast":
		return node.typ, true
	case "var":
		if variable := s.lookup(node.text); variable != nil {
			return variable.value.t, true
		}
		value, ok := s.constant(node.text)
		return value.t, ok
	}
	return fwType{}, false
}

func (s *firmwareRuntimeState) eval(node *fwNode) fwValue {
	zero := fwValue{t: s.intType()}
	if node == nil {
		return zero
	}
	s.spend(1)
	if s.halted {
		return zero
	}
	switch node.op {
	case "num":
		return node.val
	case "bad":
		s.unsupported("unsupported code: " + node.text)
		return zero
	case "seq":
		var last fwValue
		for _, kid := range node.kids {
			last = s.eval(kid)
		}
		return last
	case "decl":
		s.declare(node)
		return zero
	case "var":
		if variable := s.lookup(node.text); variable != nil {
			if variable.unset {
				s.unsupported("variable " + node.text + " is read before it has a value")
				variable.unset = false
			}
			return variable.value
		}
		if value, ok := s.constant(node.text); ok {
			return value
		}
		s.unsupported("undefined identifier " + node.text)
		return zero
	case "assign", "incr", "postincr":
		return s.assign(node)
	case "cast":
		return s.convert(s.eval(node.kids[0]), node.typ)
	case "ternary":
		picked, other := node.kids[1], node.kids[2]
		if !s.truth(s.eval(node.kids[0])) {
			picked, other = other, picked
		}
		value := s.eval(picked)
		if t, ok := s.typeOf(other); ok && t != value.t && t.kind <= fwFloat && value.t.kind <= fwFloat {
			return s.convert(value, s.common(t, value.t))
		}
		return value
	case "unary":
		value := s.eval(node.kids[0])
		if node.text == "!" {
			return fwBoolValue(!s.truth(value))
		}
		if value.t.kind == fwFloat && node.text != "~" {
			if node.text == "-" {
				value.f = -value.f
			}
			return value
		}
		switch node.text {
		case "-":
			return s.operate("-", zero, value)
		case "~":
			return s.operate("^", fwValue{t: s.intType(), i: -1}, value)
		}
		return s.operate("+", zero, value)
	case "binary":
		left := s.eval(node.kids[0])
		switch node.text {
		case "&&":
			return fwBoolValue(s.truth(left) && s.truth(s.eval(node.kids[1])))
		case "||":
			return fwBoolValue(s.truth(left) || s.truth(s.eval(node.kids[1])))
		}
		return s.operate(node.text, left, s.eval(node.kids[1]))
	case "method":
		return s.textMethod(s.eval(node.kids[0]), node.text, node.kids[1:])
	case "call":
		return s.callNode(node)
	}
	return zero
}

func (s *firmwareRuntimeState) declare(node *fwNode) {
	scope := s.globals
	local := len(s.scopes) > 0
	if local {
		scope = s.scopes[len(s.scopes)-1]
	}
	if node.typ.static && local {
		if variable, ok := s.statics[node]; ok {
			scope[node.text] = variable
			return
		}
	}
	variable := &fwVar{unset: local && !node.typ.static && node.typ.kind <= fwFloat && len(node.kids) == 0}
	zeroType := node.typ
	zeroType.static = false
	variable.value = fwValue{t: zeroType}
	if len(node.kids) > 0 && !node.typ.opaque {
		// A library object needs no constructor state.
		variable.value = s.convert(s.eval(node.kids[0]), node.typ)
	}
	scope[node.text] = variable
	if node.typ.static && local {
		s.statics[node] = variable
	}
}

func (s *firmwareRuntimeState) assign(node *fwNode) fwValue {
	target := node.kids[0]
	variable := s.lookup(target.text)
	if variable == nil {
		s.unsupported("assignment to undefined variable " + target.text)
		if len(node.kids) > 1 {
			return s.eval(node.kids[1])
		}
		return fwValue{t: s.intType()}
	}
	before := variable.value
	var value fwValue
	switch {
	case node.op != "assign":
		before = s.eval(target)
		value = s.operate(node.text, before, fwIntValue(s.intType(), 1))
	case node.text != "":
		right := s.eval(node.kids[1])
		value = s.operate(node.text, s.eval(target), right)
	default:
		value = s.eval(node.kids[1])
	}
	variable.value = s.convert(value, variable.value.t)
	variable.unset = false
	if node.op == "postincr" {
		return before
	}
	return variable.value
}

// makeString joins two pieces of text within the size a board could hold.
func (s *firmwareRuntimeState) makeString(left, right string) fwValue {
	if len(left)+len(right) > firmwareMaxTextBytes {
		s.unsupported(fmt.Sprintf("a String grew past %d bytes", firmwareMaxTextBytes))
		return fwStringValue(left)
	}
	s.spend((len(left) + len(right)) / 16)
	return fwStringValue(left + right)
}

func (s *firmwareRuntimeState) serial(text string) {
	s.serialBytes += len(text)
	if s.serialBytes > firmwareMaxSerialBytes {
		s.fail(fmt.Sprintf("serial output exceeds %d bytes", firmwareMaxSerialBytes))
		return
	}
	for {
		line, rest, found := strings.Cut(text, "\n")
		s.serialLine.WriteString(line)
		if !found {
			return
		}
		s.result.SerialOutput = append(s.result.SerialOutput, strings.TrimSuffix(s.serialLine.String(), "\r"))
		s.serialLine.Reset()
		text = rest
	}
}

func (s *firmwareRuntimeState) advance(us int64) { s.result.DurationUS += us }

// ---- calls ----

func (s *firmwareRuntimeState) callNode(node *fwNode) fwValue {
	name, args := node.text, node.kids
	if _, ok := s.functions[name]; ok {
		values := make([]fwValue, len(args))
		for i, arg := range args {
			values[i] = s.eval(arg)
		}
		return s.call(name, values)
	}
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		if variable := s.lookup(name[:dot]); variable != nil && variable.value.t.kind == fwText {
			return s.textMethod(variable.value, name[dot+1:], args)
		}
	}
	if value, ok := s.builtin(name, args); ok {
		return value
	}
	s.unsupported("unsupported call: " + name)
	return fwValue{t: s.intType()}
}

func (s *firmwareRuntimeState) textMethod(value fwValue, name string, args []*fwNode) fwValue {
	if value.t.kind != fwText || value.t.literal {
		s.unsupported("unsupported call: " + name)
		return fwValue{t: s.intType()}
	}
	text := value.s
	number := func(i int) int { return int(max(-1, min(s.integer(args[i], fwLong), firmwareMaxTextBytes+1))) }
	other := func() string { t, _ := s.textOf(s.eval(args[0])); return t }
	switch key := name + "/" + strconv.Itoa(len(args)); key {
	case "length/0":
		return fwIntValue(fwType{kind: fwInt, bits: s.intBits, unsigned: true}, int64(len(text)))
	case "isEmpty/0":
		return fwBoolValue(text == "")
	case "c_str/0":
		return fwValue{t: fwType{kind: fwText, literal: true}, s: text}
	case "equals/1":
		return fwBoolValue(text == other())
	case "startsWith/1":
		return fwBoolValue(strings.HasPrefix(text, other()))
	case "endsWith/1":
		return fwBoolValue(strings.HasSuffix(text, other()))
	case "indexOf/1":
		return fwIntValue(s.intType(), int64(strings.Index(text, other())))
	case "charAt/1":
		if i := number(0); i >= 0 && i < len(text) {
			return fwIntValue(s.charType(), int64(text[i]))
		}
		return fwIntValue(s.charType(), 0)
	case "substring/1", "substring/2":
		from, to := number(0), len(text)
		if len(args) == 2 {
			to = min(number(1), len(text))
		}
		if from < 0 || to < 0 {
			break
		}
		if from > to {
			from, to = to, from
		}
		return fwStringValue(text[min(from, len(text)):to])
	case "toInt/0":
		digits := strings.TrimLeft(text, " \t\r\n")
		end := 0
		for end < len(digits) && (digits[end] >= '0' && digits[end] <= '9' || end == 0 && (digits[end] == '-' || digits[end] == '+')) {
			end++
		}
		parsed, _ := strconv.ParseInt(digits[:end], 10, 64)
		return fwIntValue(fwLong, parsed)
	}
	s.unsupported("unsupported String call: " + name)
	return fwValue{t: s.intType()}
}

func (s *firmwareRuntimeState) integer(node *fwNode, t fwType) int64 {
	return s.convert(s.eval(node), t).i
}

func (s *firmwareRuntimeState) float(node *fwNode) float64 {
	return s.convert(s.eval(node), s.doubleType()).f
}

// pinKey is the key of a pin in pin_modes, pin_states and the input options:
// the name for A0-style pins, otherwise the number.
func (s *firmwareRuntimeState) pinKey(node *fwNode) string {
	if node.op == "var" && s.lookup(node.text) == nil {
		if _, ok := analogPinIndex(node.text); ok {
			return node.text
		}
	}
	return strconv.FormatInt(s.integer(node, s.intType()), 10)
}

// pinInput finds the configured value of a pin by its name or its number.
func pinInput[T any](s *firmwareRuntimeState, inputs map[string]T, key string) (T, bool) {
	if value, ok := inputs[key]; ok {
		return value, true
	}
	if index, ok := analogPinIndex(key); ok {
		value, found := inputs[strconv.Itoa(s.analogPin(index))]
		return value, found
	}
	for name, value := range inputs {
		if index, ok := analogPinIndex(name); ok && strconv.Itoa(s.analogPin(index)) == key {
			return value, true
		}
	}
	var none T
	return none, false
}

// printText is the text Serial.print(value, format) sends.
func (s *firmwareRuntimeState) printText(args []*fwNode) string {
	if len(args) == 0 {
		return ""
	}
	value := s.eval(args[0])
	if len(args) == 1 {
		text, _ := s.textOf(value)
		return text
	}
	format := s.integer(args[1], s.intType())
	switch {
	case value.t.kind == fwFloat && format >= 0 && format <= 20:
		return arduinoFloat(value.f, int(format))
	case value.t.kind == fwInt && format >= 2 && format <= 36:
		return s.intText(value, int(format))
	}
	s.unsupported("unsupported print format")
	return ""
}

// builtin runs the Arduino calls the runtime models. ok is false for others.
func (s *firmwareRuntimeState) builtin(name string, args []*fwNode) (fwValue, bool) {
	void := fwValue{t: fwType{kind: fwVoid}}
	integer := func(v int64) (fwValue, bool) { return fwIntValue(s.intType(), v), true }
	long := func(v int64) (fwValue, bool) { return fwIntValue(fwLong, v), true }
	double := func(v float64) (fwValue, bool) { return s.toFloat(v, s.doubleType().bits), true }
	need := func(count int) bool { return len(args) == count }

	// Library objects: any object's sensor reads come from sensor_values.
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		switch method := strings.ToLower(name[dot+1:]); {
		case strings.HasSuffix(method, "readtemperature") || strings.HasSuffix(method, "gettemperature"):
			s.result.SensorReads++
			value := firstFirmwareValue(s.options.SensorValues, "temperature_c", "temperature")
			if len(args) > 0 && s.truth(s.eval(args[0])) {
				value = value*9/5 + 32 // DHT library: readTemperature(true) is Fahrenheit
			}
			return s.toFloat(value, 32), true
		case strings.HasSuffix(method, "readhumidity") || strings.HasSuffix(method, "gethumidity"):
			s.result.SensorReads++
			return s.toFloat(firstFirmwareValue(s.options.SensorValues, "humidity_percent", "humidity"), 32), true
		}
	}

	switch name {
	case "Serial.begin":
		if len(args) > 0 {
			s.result.SerialBaud = int(s.integer(args[0], fwULong))
		}
		return void, true
	case "Serial.print", "Serial.println":
		if len(args) > 2 {
			return void, false
		}
		s.serial(s.printText(args))
		if name == "Serial.println" {
			s.serial("\n")
		}
		return void, true
	case "Serial.write":
		if !need(1) {
			return void, false
		}
		value := s.eval(args[0])
		if value.t.kind != fwText {
			value = fwStringValue(string([]byte{byte(s.convert(value, fwLong).i)}))
		}
		s.serial(value.s)
		return integer(int64(len(value.s)))
	case "Serial.available":
		return integer(0)
	case "Serial.read", "Serial.peek":
		return integer(-1)
	case "Serial.flush", "Serial.setTimeout", "Serial.setDebugOutput", "Serial.end",
		"WiFi.mode", "WiFi.setHostname", "WiFi.setSleep", "WiFi.setAutoReconnect", "WiFi.persistent",
		"analogSetAttenuation", "analogSetPinAttenuation", "analogSetWidth",
		"ledcSetup", // v2 API: the pin binding comes from ledcAttachPin
		"esp_sleep_enable_ext0_wakeup", "esp_sleep_enable_ext1_wakeup", "gpio_wakeup_enable", "esp_sleep_enable_gpio_wakeup",
		"Wire.begin", "Wire.setClock", "Wire.end", "randomSeed", "yield", "interrupts", "noInterrupts":
		return void, true
	case "F", "PSTR":
		if !need(1) {
			return void, false
		}
		return s.eval(args[0]), true
	case "String":
		if len(args) == 0 {
			return fwStringValue(""), true
		}
		if need(1) {
			text, _ := s.textOf(s.eval(args[0]))
			return fwStringValue(text), true
		}
		if !need(2) {
			return void, false
		}
		value := s.eval(args[0])
		format := s.integer(args[1], s.intType())
		if value.t.kind == fwFloat && format >= 0 && format <= 20 {
			return fwStringValue(arduinoFloat(value.f, int(format))), true
		}
		if value.t.kind != fwInt || format < 2 || format > 36 || value.i < 0 && format != 10 {
			return void, false
		}
		return fwStringValue(strings.ToLower(s.intText(value, int(format)))), true

	case "pinMode":
		if !need(2) {
			return void, false
		}
		mode := s.integer(args[1], s.intType())
		if mode < 0 || mode >= int64(len(firmwarePinModes)) {
			return void, false
		}
		s.result.PinModes[s.pinKey(args[0])] = firmwarePinModes[mode]
		return void, true
	case "digitalWrite":
		if !need(2) {
			return void, false
		}
		state := "low"
		if s.integer(args[1], s.intType()) != 0 {
			state = "high"
		}
		s.result.PinStates[s.pinKey(args[0])] = state
		return void, true
	case "analogWrite":
		if !need(2) {
			return void, false
		}
		s.result.PinStates[s.pinKey(args[0])] = "pwm:" + strconv.FormatInt(s.integer(args[1], s.intType()), 10)
		return void, true
	case "digitalRead":
		if !need(1) {
			return void, false
		}
		s.result.InputReads++
		pin := s.pinKey(args[0])
		if value, ok := pinInput(s, s.options.DigitalInputs, pin); ok {
			if value != 0 {
				return integer(1)
			}
			return integer(0)
		}
		if s.result.PinStates[pin] == "high" || s.result.PinModes[pin] == "INPUT_PULLUP" {
			return integer(1)
		}
		return integer(0)
	case "analogRead", "touchRead", "analogReadMilliVolts":
		if !need(1) {
			return void, false
		}
		s.result.InputReads++
		value, ok := pinInput(s, s.options.AnalogInputs, s.pinKey(args[0]))
		full := float64(int(1)<<s.adcBits - 1)
		switch {
		case name == "analogReadMilliVolts" && ok:
			value = math.Round(value * 3300 / full)
		case name == "analogReadMilliVolts":
			value = 1650
		case name == "touchRead" && !ok:
			value = 60
		case !ok:
			value = float64(int(1) << (s.adcBits - 1))
		}
		return s.convert(fwValue{t: fwType{kind: fwFloat, bits: 64}, f: value}, s.intType()), true
	case "analogReadResolution":
		if !need(1) {
			return void, false
		}
		bits := s.integer(args[0], s.intType())
		if bits < 9 || bits > 16 {
			return void, false
		}
		s.adcBits = int(bits)
		return void, true
	case "ledcAttachPin":
		if !need(2) {
			return void, false
		}
		s.ledcPins[int(s.integer(args[1], fwLong))] = s.pinKey(args[0])
		return void, true
	case "ledcAttach", "ledcAttachChannel":
		// v3 API: ledcAttach(pin, freq, resolution) binds by pin.
		if len(args) == 0 {
			return void, false
		}
		s.ledcPins[-1-int(s.integer(args[0], fwLong))] = s.pinKey(args[0])
		return fwBoolValue(true), true
	case "ledcWrite":
		if !need(2) {
			return void, false
		}
		key := int(s.integer(args[0], fwLong))
		pin, ok := s.ledcPins[key]
		if !ok {
			pin, ok = s.ledcPins[-1-key]
		}
		if !ok {
			pin = s.pinKey(args[0])
		}
		s.result.PinStates[pin] = "pwm:" + strconv.FormatInt(s.integer(args[1], fwULong), 10)
		return void, true

	case "delay":
		if !need(1) {
			return void, false
		}
		s.advance(s.integer(args[0], fwULong) * 1_000)
		return void, true
	case "delayMicroseconds":
		if !need(1) {
			return void, false
		}
		s.advance(s.integer(args[0], fwType{kind: fwInt, bits: s.intBits, unsigned: true}))
		return void, true
	case "millis", "micros":
		s.timeRead = true
		now := s.result.DurationUS
		if name == "millis" {
			now /= 1_000
		}
		return fwIntValue(fwULong, now), true

	case "WiFi.begin":
		s.wifiBegun = true
		s.advance(1_500_000) // association + DHCP on a typical AP
		return void, true
	case "WiFi.disconnect":
		s.wifiBegun = false
		return void, true
	case "WiFi.status":
		status := "WL_DISCONNECTED"
		if s.wifiBegun && s.options.WiFiAvailable() {
			status = "WL_CONNECTED"
		} else if s.wifiBegun {
			status = "WL_NO_SSID_AVAIL"
		}
		return integer(firmwareConstants[status])
	case "WiFi.RSSI":
		if s.wifiBegun && s.options.WiFiAvailable() {
			return long(-58)
		}
		return long(0)

	case "esp_sleep_enable_timer_wakeup", "esp_deep_sleep_start", "esp_deep_sleep", "ESP.deepSleep":
		if name != "esp_deep_sleep_start" {
			if len(args) == 0 {
				return void, false
			}
			s.result.SleepWakeUS = s.integer(args[0], fwType{kind: fwInt, bits: 64})
		}
		if name != "esp_sleep_enable_timer_wakeup" {
			s.result.DeepSleep = true
			s.halted = true
		}
		return void, true
	case "ESP.restart", "esp_restart":
		s.result.Restarted = true
		s.halted = true
		return void, true
	case "ESP.getFreeHeap", "esp_get_free_heap_size":
		return fwIntValue(fwULong, 250_000), true
	case "ESP.getChipCores":
		if s.options.Board == "esp32c3" || s.options.Board == "esp32c6" {
			return integer(1)
		}
		return integer(2)
	case "ESP.getCpuFreqMHz", "getCpuFrequencyMhz":
		if s.options.Board == "esp32c3" || s.options.Board == "esp32c6" {
			return fwIntValue(fwULong, 160), true
		}
		return fwIntValue(fwULong, 240), true
	case "temperatureRead":
		return s.toFloat(firstFirmwareValue(s.options.SensorValues, "chip_temperature_c", "temperature_c")+10, 32), true

	case "Wire.beginTransmission":
		if !need(1) {
			return void, false
		}
		s.i2cAddress = int(s.integer(args[0], fwLong)) & 0x7F
		s.i2cBytes = []int{}
		return void, true
	case "Wire.write":
		if !need(1) {
			return void, false
		}
		value := s.eval(args[0])
		if value.t.kind == fwText {
			return void, false
		}
		s.i2cBytes = append(s.i2cBytes, int(s.convert(value, fwLong).i)&0xFF)
		return integer(1)
	case "Wire.endTransmission":
		status, code := "ack", int64(0)
		if !virtualI2CAddressPresent(s.result.VirtualDevices, s.i2cAddress) && !s.options.hasI2CData(s.i2cAddress) {
			status, code = "nack", 2
		}
		s.result.I2CTransactions = append(s.result.I2CTransactions, I2CTransaction{TimeUS: s.result.DurationUS, Address: s.i2cAddress, Bytes: append([]int{}, s.i2cBytes...), Status: status})
		s.i2cAddress, s.i2cBytes = -1, nil
		return integer(code)
	case "Wire.requestFrom":
		if len(args) < 2 {
			return void, false
		}
		return integer(int64(s.i2cRequest(int(s.integer(args[0], fwLong)), int(s.integer(args[1], fwLong)))))
	case "Wire.available":
		return integer(int64(len(s.i2cRead)))
	case "Wire.read":
		if len(s.i2cRead) == 0 {
			return integer(-1)
		}
		b := s.i2cRead[0]
		s.i2cRead = s.i2cRead[1:]
		return integer(int64(b))

	case "random":
		// Runs must be reproducible, so the value is fixed but in range.
		low, high := int64(0), int64(math.MaxInt32)
		if need(1) {
			high = s.integer(args[0], fwLong)
		} else if need(2) {
			low, high = s.integer(args[0], fwLong), s.integer(args[1], fwLong)
		}
		s.result.Warnings = appendUnique(s.result.Warnings, "random() returns one fixed value in the simulation")
		if high <= low {
			return long(low)
		}
		return long(low + 4%(high-low))
	case "esp_random":
		s.result.Warnings = appendUnique(s.result.Warnings, "random() returns one fixed value in the simulation")
		return fwIntValue(fwULong, 4), true
	case "map":
		if !need(5) {
			return void, false
		}
		v := [5]int64{}
		for i, arg := range args {
			v[i] = s.integer(arg, fwLong)
		}
		if v[1] == v[2] {
			s.unsupported("map() with an empty input range")
			return long(v[3])
		}
		wrap := func(n int64) int64 { return wrapFirmwareInt(fwLong, n) }
		return long(wrap(wrap(v[0]-v[1])*wrap(v[4]-v[3]))/wrap(v[2]-v[1]) + v[3])
	case "constrain", "min", "max":
		if name == "constrain" && !need(3) || name != "constrain" && !need(2) {
			return void, false
		}
		value, limit := s.eval(args[0]), s.eval(args[1])
		less := s.truth(s.operate("<", value, limit))
		if name == "min" {
			if !less {
				value, limit = limit, value
			}
		} else if less {
			value, limit = limit, value
		}
		if name == "constrain" {
			if !less {
				if high := s.eval(args[2]); s.truth(s.operate(">", value, high)) {
					value = high
				}
			}
			return value, true
		}
		return s.convert(value, s.common(value.t, limit.t)), true
	case "abs":
		if !need(1) {
			return void, false
		}
		value := s.eval(args[0])
		if value.t.kind == fwFloat {
			value.f = math.Abs(value.f)
			return value, true
		}
		if s.truth(s.operate("<", value, fwValue{t: s.intType()})) {
			value = s.operate("-", fwValue{t: s.intType()}, value)
		}
		return value, true
	case "round":
		if !need(1) {
			return void, false
		}
		value := fwValue{t: fwType{kind: fwFloat, bits: 64}, f: math.Round(s.float(args[0]))}
		if s.avr {
			return s.convert(value, fwLong), true
		}
		return value, true
	case "pow", "atan2", "fmod":
		if !need(2) {
			return void, false
		}
		return double(map[string]func(float64, float64) float64{"pow": math.Pow, "atan2": math.Atan2, "fmod": math.Mod}[name](s.float(args[0]), s.float(args[1])))
	case "isnan", "isinf":
		if !need(1) {
			return void, false
		}
		value := s.float(args[0])
		return fwBoolValue(name == "isnan" && math.IsNaN(value) || name == "isinf" && math.IsInf(value, 0)), true
	case "highByte", "lowByte":
		if !need(1) {
			return void, false
		}
		value := s.integer(args[0], fwLong)
		if name == "highByte" {
			value >>= 8
		}
		return fwIntValue(fwType{kind: fwInt, bits: 8, unsigned: true}, value), true
	case "bitRead":
		if !need(2) {
			return void, false
		}
		return s.operate("&", s.operate(">>", s.convert(s.eval(args[0]), fwULong), s.eval(args[1])), fwIntValue(s.intType(), 1)), true
	}
	if fn, ok := firmwareMath[name]; ok && need(1) {
		return double(fn(s.float(args[0])))
	}
	if strings.HasSuffix(name, ".begin") {
		// Sensor and bus objects are ready immediately. The result is an
		// object, so a sketch that tests it counts as unsupported.
		return void, true
	}
	return void, false
}

var firmwareMath = map[string]func(float64) float64{
	"fabs": math.Abs, "sqrt": math.Sqrt, "floor": math.Floor, "ceil": math.Ceil, "exp": math.Exp, "log": math.Log, "log10": math.Log10,
	"sin": math.Sin, "cos": math.Cos, "tan": math.Tan, "asin": math.Asin, "acos": math.Acos, "atan": math.Atan,
}

func firstFirmwareValue(values map[string]float64, keys ...string) float64 {
	for _, key := range keys {
		if value, ok := values[key]; ok {
			return value
		}
	}
	return 0
}

// ---- board pin header ----

var (
	firmwareGPIOPattern     = regexp.MustCompile(`^(?:GPIO|GP|IO|D)(\d{1,3})$`)
	firmwareAVRPortPattern  = regexp.MustCompile(`^P([BCD])([0-7])$`)
	firmwarePinNameSplitter = regexp.MustCompile(`[^A-Za-z0-9_]+`)
)

// firmwareGPIO reads the GPIO number from a pin's names. Only names that say
// so (GPIO4, IO4, GP4, D4) count: a bare number is the package pin, and an
// STM32 name such as PA5 has no plain number.
func firmwareGPIO(component Component, pin Pin) (int, bool) {
	atmega328 := strings.Contains(strings.ToLower(component.Name+" "+component.Value+" "+component.MPN), "atmega328")
	for _, candidate := range []string{pin.Name, pin.Number, pin.ID} {
		for _, part := range firmwarePinNameSplitter.Split(strings.ToUpper(candidate), -1) {
			if match := firmwareGPIOPattern.FindStringSubmatch(part); match != nil {
				gpio, _ := strconv.Atoi(match[1])
				return gpio, true
			}
			// The ATmega328 ports have fixed Arduino numbers.
			if match := firmwareAVRPortPattern.FindStringSubmatch(part); match != nil && atmega328 {
				bit, _ := strconv.Atoi(match[2])
				if match[1] == "D" {
					return bit, true
				}
				if bit <= 5 {
					return bit + map[string]int{"B": 8, "C": 14}[match[1]], true
				}
			}
		}
	}
	return 0, false
}

// firmwareBoardPins maps net names to the MCU GPIO numbers they connect to,
// as PIN_<NET> constants. A nil definition returns an empty map.
func firmwareBoardPins(def *Definition) map[string]int {
	pins, _ := firmwareBoardNets(def)
	return pins
}

// firmwareBoardNets also returns the signal nets whose MCU pin does not name
// a GPIO, as "PIN_<NET>: <designator> pin <number>".
func firmwareBoardNets(def *Definition) (map[string]int, []string) {
	out, unnamed := map[string]int{}, []string{}
	if def == nil {
		return out, unnamed
	}
	netByNode := map[string]Net{}
	for _, net := range def.Nets {
		for _, node := range net.Nodes {
			netByNode[node.ComponentID+":"+node.PinID] = net
		}
	}
	for _, component := range def.Components {
		if !isMCUComponent(component) {
			continue
		}
		for _, pin := range component.Pins {
			net, ok := netByNode[component.ID+":"+pin.ID]
			if !ok || isFirmwarePowerNet(net) {
				continue
			}
			name := "PIN_" + firmwareMacroName(firstNonEmpty(net.Name, net.ID))
			gpio, ok := firmwareGPIO(component, pin)
			if !ok {
				unnamed = append(unnamed, fmt.Sprintf("%s: %s pin %s", name, firmwareMacroName(component.Designator), firmwareMacroName(firstNonEmpty(pin.Number, pin.ID))))
				continue
			}
			if _, exists := out[name]; !exists {
				out[name] = gpio
			}
		}
	}
	return out, unnamed
}

func isMCUComponent(c Component) bool {
	if c.Model != nil && strings.EqualFold(c.Model.Kind, "mcu") {
		return true
	}
	text := strings.ToLower(c.Name + " " + c.Value + " " + c.MPN)
	for _, hint := range []string{"esp32", "atmega", "rp2040", "stm32", "attiny", "samd", "nrf52", "microcontroller", "arduino"} {
		if strings.Contains(text, hint) {
			return true
		}
	}
	return false
}

func isFirmwarePowerNet(net Net) bool {
	upper := strings.ToUpper(net.ID + " " + net.Name)
	for _, hint := range []string{"GND", "VCC", "VDD", "3V3", "5V", "VBUS", "VIN", "VBAT"} {
		if strings.Contains(upper, hint) {
			return true
		}
	}
	return false
}

func firmwareMacroName(v string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(v) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "_") {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

// renderFirmwareHeader writes board_pins.h for the design's MCU.
func renderFirmwareHeader(def *Definition) []byte {
	pins, unnamed := firmwareBoardNets(def)
	names := make([]string, 0, len(pins))
	for name := range pins {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("// Generated by PCB Studio from the board net list. Do not edit.\n")
	fmt.Fprintf(&b, "// Design: %s, board: %s\n", def.Name, inferFirmwareBoard(def))
	b.WriteString("#pragma once\n\n")
	for _, name := range names {
		fmt.Fprintf(&b, "#define %s %d\n", name, pins[name])
	}
	if len(names) == 0 {
		b.WriteString("// No MCU GPIO pins with signal nets were found.\n")
	}
	if len(unnamed) > 0 {
		b.WriteString("\n// These pins do not name a GPIO (GPIO4, IO4, D4), so they have no constant:\n")
		for _, line := range unnamed {
			b.WriteString("//   " + line + "\n")
		}
	}
	return []byte(b.String())
}

// firmwareGate runs the revision's stored firmware for the readiness gate.
func firmwareGate(def *Definition) (*FirmwareRunResult, []Check) {
	spec := def.Firmware
	if spec == nil && def.Wiring != nil && def.Wiring.Firmware != nil && strings.TrimSpace(def.Wiring.Firmware.Source) != "" {
		spec = &FirmwareSpec{Board: def.Wiring.Firmware.Board, Source: def.Wiring.Firmware.Source}
	}
	if spec == nil || strings.TrimSpace(spec.Source) == "" {
		return nil, []Check{{Code: "FIRMWARE_MISSING", Severity: "warning", Message: "No firmware is stored on the revision; set it with firmware.set to gate on a simulated run"}}
	}
	result, err := runFirmwareLab(def, FirmwareOptions{Source: spec.Source, Board: spec.Board, Iterations: spec.Iterations, SensorValues: spec.SensorValues, DigitalInputs: spec.DigitalInputs, AnalogInputs: spec.AnalogInputs, I2CReadData: spec.I2CReadData, WiFi: spec.WiFi})
	if err != nil {
		return nil, []Check{{Code: "FIRMWARE_SIMULATION", Severity: "error", Message: "Firmware did not run: " + err.Error()}}
	}
	checks := []Check{}
	if result.Status == "failed" {
		checks = append(checks, Check{Code: "FIRMWARE_SIMULATION", Severity: "error", Message: "Firmware run failed: " + strings.Join(result.Warnings, "; ")})
	}
	if result.Unsupported > 0 {
		checks = append(checks, Check{Code: "FIRMWARE_UNSUPPORTED", Severity: "error", Message: fmt.Sprintf("%d statements or calls are outside the behavioral runtime, so the run does not prove the firmware", result.Unsupported)})
	}
	output := strings.Join(result.SerialOutput, "\n")
	for _, want := range spec.ExpectSerial {
		if !strings.Contains(output, want) {
			checks = append(checks, Check{Code: "FIRMWARE_EXPECTATION", Severity: "error", Message: fmt.Sprintf("Serial output lacks %q", want)})
		}
	}
	for _, tx := range result.I2CTransactions {
		if tx.Status == "nack" {
			checks = append(checks, Check{Code: "FIRMWARE_I2C_NACK", Severity: "error", Message: fmt.Sprintf("No virtual device acknowledged I2C address 0x%02X", tx.Address)})
		}
	}
	return result, checks
}

// firmwareDefaultADCBits is the analogRead resolution after reset: 10-bit on
// AVR-style boards, 12-bit on ESP32 parts.
func firmwareDefaultADCBits(board string) int {
	if strings.HasPrefix(strings.ToLower(board), "esp32") {
		return 12
	}
	return 10
}

// i2cRequest models Wire.requestFrom: a present virtual device answers with
// the next count bytes of its register stream (options.I2CReadData, cycled);
// an absent address NACKs and returns 0 bytes.
func (s *firmwareRuntimeState) i2cRequest(address, count int) int {
	if count < 0 {
		count = 0
	}
	if count > 64 {
		count = 64
	}
	s.i2cRead = s.i2cRead[:0]
	status := "ack"
	if !virtualI2CAddressPresent(s.result.VirtualDevices, address) && !s.options.hasI2CData(address) {
		status, count = "nack", 0
	}
	data := s.options.i2cData(address)
	for i := 0; i < count; i++ {
		b := 0
		if len(data) > 0 {
			b = data[(s.i2cCursor[address]+i)%len(data)] & 0xFF
		}
		s.i2cRead = append(s.i2cRead, b)
	}
	s.i2cCursor[address] += count
	s.result.I2CTransactions = append(s.result.I2CTransactions, I2CTransaction{TimeUS: s.result.DurationUS, Address: address, Bytes: append([]int{}, s.i2cRead...), Status: status, Direction: "read"})
	return count
}
