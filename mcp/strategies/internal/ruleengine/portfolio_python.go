package ruleengine

import (
	"bufio"
	stdctx "context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

//go:embed python/worker.py
var pythonRunner string

// PythonVersion binds the source and the adapter. A runner change requires an
// explicit new version instead of silently reinterpreting a saved program.
func PythonVersion(src string) string {
	return hedgeDigest([]string{"python-paper/1", pythonRunner, src})
}

type pythonProcess struct {
	cmd         *exec.Cmd
	cancel      stdctx.CancelFunc
	writer      *json.Encoder
	reader      *bufio.Scanner
	symbols     []string
	started     bool
	interpreter string
}
type pythonReply struct {
	Ready   bool
	Python  string
	Error   string
	Weights map[string]float64
	Memory  string
	Block   []string
}

func (p *pythonProcess) close() {
	p.cancel()
	_ = p.cmd.Wait()
}
func (p *pythonProcess) exchange(x any) (pythonReply, error) {
	var r pythonReply
	if err := p.writer.Encode(x); err != nil || !p.reader.Scan() {
		return r, errors.New("isolated Python worker stopped (check CPython, OS sandbox, memory and time limits)")
	}
	if err := json.Unmarshal(p.reader.Bytes(), &r); err != nil {
		return r, errors.New("invalid Python response")
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}
func startPython(parent stdctx.Context, src string, s hedgeSpec) (*pythonProcess, error) {
	if strings.TrimSpace(src) == "" || len(src) > 24576 {
		return nil, errors.New("Python source must be 1–24576 bytes")
	}
	// Use only administrator-installed interpreters. Never inherit app secrets,
	// module search paths, stdout, extra handles or the app's working directory.
	bin := "/usr/bin/python3"
	for _, path := range []string{"/opt/homebrew/bin/python3", "/usr/local/bin/python3", bin} {
		if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() {
			bin = path
			break
		}
	}
	ctx, cancel := stdctx.WithTimeout(parent, 90*time.Second)
	cmd := exec.CommandContext(ctx, bin, "-I", "-S", "-B", "-u", "-c", pythonRunner)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	p := &pythonProcess{symbols: []string{}, cmd: cmd, cancel: cancel, writer: json.NewEncoder(in), reader: bufio.NewScanner(out)}
	p.reader.Buffer(nil, 65538)
	if err = cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start isolated CPython: %w", err)
	}
	if runtime.GOOS == "darwin" {
		go watchPythonRSS(ctx, cancel, cmd.Process.Pid)
	}
	for _, g := range s.Groups {
		p.symbols = append(p.symbols, g.Legs[0].Symbol)
	}
	args := map[string]any{"source": src, "symbols": p.symbols, "window": 1, "params": map[string]float64{}}
	if s.Python != nil {
		args["window"] = s.Python.Window
		if s.Python.Params != nil {
			args["params"] = s.Python.Params
		}
	}
	r, err := p.exchange(args)
	if err != nil || !r.Ready {
		p.close()
		if err == nil {
			err = errors.New("Python sandbox unavailable")
		}
		return nil, err
	}
	p.interpreter = r.Python
	return p, nil
}

// Darwin does not enforce Linux's RLIMIT_AS. Check resident size separately.
func watchPythonRSS(ctx stdctx.Context, cancel stdctx.CancelFunc, pid int) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c := exec.CommandContext(ctx, "/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid))
			c.Env = []string{"LANG=C"}
			raw, err := c.Output()
			rss, e := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || e != nil || rss > 256*1024 {
				cancel()
				return
			}
		}
	}
}
func ValidatePython(ctx stdctx.Context, src string) (string, error) {
	p, err := startPython(ctx, src, hedgeSpec{})
	if err != nil {
		return "", err
	}
	defer p.close()
	return p.interpreter, nil
}

// Only the trailing observations through this close are ever sent to the child.
// Feed new rows incrementally. A restarted child receives the same initial window.
func (p *pythonProcess) step(b *hedgeBook, window []hedgeFrame, end bool) (hedgeEvent, error) {
	f := window[len(window)-1]
	e, err := b.step(f, end)
	if err != nil || b.Status != "active" {
		return e, err
	}
	if p.started {
		window = window[len(window)-1:]
	}
	rows := make([][]any, 0, len(window))
	for _, fr := range window {
		prices, volumes, rates := make([]float64, len(p.symbols)), make([]float64, len(p.symbols)), make([]float64, len(p.symbols))
		for i, s := range p.symbols {
			k := "perp:" + s
			prices[i], volumes[i] = fr.Marks[k], fr.Quote[k]
			for _, r := range fr.Funding[k] {
				rates[i] += r.Rate
			}
		}
		rows = append(rows, []any{fr.At.Unix(), prices, volumes, rates})
	}
	qty := map[string]float64{}
	for k, v := range b.Qty {
		qty[strings.TrimPrefix(k, "perp:")] = v
	}
	r, err := p.exchange(map[string]any{"rows": rows, "start": b.Start.Unix(), "at": f.At.Unix(), "equity": b.Equity, "positions": qty, "gross": b.Spec.Gross, "memory": b.Memory})
	if err != nil {
		return e, fmt.Errorf("Python at %s: %w", f.At.Format(time.RFC3339), err)
	}
	p.started = true
	if len(r.Memory) > 8192 || r.Memory == "" {
		return e, errors.New("invalid Python memory")
	}
	b.Memory = r.Memory
	allowed := map[string]bool{}
	for _, s := range p.symbols {
		allowed[s] = true
	}
	b.Guards = nil
	for _, s := range r.Block {
		if !allowed[s] {
			return e, errors.New("invalid short guard")
		}
		if b.Guards == nil {
			b.Guards = map[string]bool{}
		}
		b.Guards["perp:"+s] = true
	}
	e.Guards = b.Guards
	if r.Weights != nil {
		b.Weights = map[string]float64{}
		gross := 0.
		for s, w := range r.Weights {
			if !allowed[s] || !finite(w) || w != 0 && f.Marks["perp:"+s] <= 0 {
				return e, errors.New("invalid Python weight or unavailable symbol")
			}
			gross += math.Abs(w)
			b.Weights["perp:"+s] = w
		}
		if gross > b.Spec.Gross+1e-8 {
			return e, errors.New("Python weights exceed gross exposure limit")
		}
		b.Due = f.At.Add(time.Duration(b.Spec.Python.Delay) * hedgeInterval)
	}
	for k := range b.Guards {
		if b.Weights[k] < 0 {
			delete(b.Weights, k)
		}
	}
	return e, nil
}

func (b *hedgeBook) pythonProcess(ctx stdctx.Context, src string) (*pythonProcess, error) {
	if b.Spec.Python == nil || PythonVersion(src) != b.Spec.Python.Version {
		return nil, errors.New("Python source version mismatch")
	}
	return startPython(ctx, src, b.Spec)
}

// PythonReplay uses the same decision and accounting path for research windows.
// The caller supplies exactly the window's initial lookback and decision bars.
func PythonReplay(ctx stdctx.Context, source string, spec any, frames []PaperFrame) (PaperBook, []float64, error) {
	var s hedgeSpec
	data, err := json.Marshal(spec)
	if err != nil {
		return PaperBook{}, nil, err
	}
	if err = json.Unmarshal(data, &s); err != nil {
		return PaperBook{}, nil, err
	}
	if err = s.validate(); err != nil {
		return PaperBook{}, nil, err
	}
	if s.Python == nil || len(frames) <= s.window() {
		return PaperBook{}, nil, errors.New("insufficient Python history")
	}
	b := newHedge("research", s, frames[s.window()-1].At)
	b.Mode = "history"
	b.End = frames[len(frames)-1].At
	p, err := b.pythonProcess(ctx, source)
	if err != nil {
		return PaperBook{}, nil, err
	}
	defer p.close()
	ev, err := b.evaluateWith(frames, b.Start, nil, p)
	if err != nil {
		return PaperBook{}, nil, err
	}
	var marks []float64
	for _, e := range ev {
		if e.Frame.At.Hour() == 0 || e.Frame.At.Equal(b.Last) {
			marks = append(marks, e.Equity)
		}
	}
	return *b, marks, nil
}
