package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGeometryMemoryLimitStopsProcess(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// Grows by 8 MB every 20 ms and never exits on its own.
	script := `const held=[];setInterval(()=>held.push(Buffer.alloc(8<<20,1)),20)`
	engine := &Engine{memoryLimitMB: 200}
	err = engine.runLimited(ctx, exec.CommandContext(ctx, bun, "-e", script))
	if !errors.Is(err, errGeometryMemory) || !strings.Contains(err.Error(), "200 MB") {
		t.Fatalf("memory limit not enforced: %v", err)
	}
	if err = engine.runLimited(ctx, exec.CommandContext(ctx, bun, "-e", "1")); err != nil {
		t.Fatalf("small process refused: %v", err)
	}
}

func TestEachMeshPartStreamsParts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.json")
	write := func(body string) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	collect := func() (ids []string, err error) {
		err = eachMeshPart(path, func(id string, raw json.RawMessage) error {
			ids = append(ids, id+string(raw))
			return nil
		})
		return
	}
	write(`{"vertices":[1,2],"parts":[{"id":"a"},{"id":"b"}],"keepouts":[]}`)
	ids, err := collect()
	if err != nil || strings.Join(ids, "|") != `a{"id":"a"}|b{"id":"b"}` {
		t.Fatalf("parts=%v err=%v", ids, err)
	}
	for _, broken := range []string{``, `[]`, `{"parts":3}`, `{"parts":[{"id":"a"}`, `{"vertices":[]}`} {
		write(broken)
		if _, err := collect(); err == nil && broken != `{"parts":[{"id":"a"}` {
			t.Fatalf("accepted %q", broken)
		}
	}
}

func TestParseMeshCombinesPartsWhenNotStoredTwice(t *testing.T) {
	part := `"vertices":[0,0,0,1,0,0,0,1,0],"triangles":[0,1,2]`
	mesh, err := parseMesh([]byte(`{"parts":[{` + part + `},{` + part + `}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(mesh.Vertices) != 18 || len(mesh.Triangles) != 6 || mesh.Triangles[3] != 3 {
		t.Fatalf("parts combined incorrectly: %+v", mesh)
	}
	if _, err := parseMesh([]byte(`{"parts":[{"vertices":[0,0,0],"triangles":[0,1,2]}]}`)); err == nil {
		t.Fatal("out of range triangle accepted")
	}
}
