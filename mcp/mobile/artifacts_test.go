package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testBundle(t *testing.T, name string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(bytes.Repeat([]byte{1}, maxArtifactPart+1)); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func uploadArgs(s Session, filename string, b []byte) map[string]any {
	return map[string]any{"action": "upload_init", "session_id": s.ID, "filename": filename, "size_bytes": len(b), "sha256": fmt.Sprintf("%x", sha256.Sum256(b))}
}
func TestPrivateUploadsLocalAndRemote(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprint(remote), func(t *testing.T) {
			e, _ := fixture(t)
			s := openFixture(t, e, "p")
			var api Executor = e
			if remote {
				srv := httptest.NewServer(runnerHandler(e, testToken))
				defer srv.Close()
				client, err := newRemote(srv.URL, testToken)
				if err != nil {
					t.Fatal(err)
				}
				api = client
			}
			b := testBundle(t, "AndroidManifest.xml")
			init := execute(t, api, "p", "mobile_app", uploadArgs(s, "../../test.apk", b)).(map[string]any)
			aid := str(init, "artifact_id")
			call := func(action string, offset int, body []byte, fail bool) {
				t.Helper()
				args := map[string]any{"action": action, "session_id": s.ID, "artifact_id": aid, "offset": offset, "content_base64": base64.StdEncoding.EncodeToString(body)}
				_, err := api.Execute(context.Background(), "p", "mobile_app", args)
				if (err != nil) != fail {
					t.Fatalf("%s error %v expected failure %v", action, err, fail)
				}
			}
			call("install", 0, nil, true)
			call("upload_part", 1, b[:1], true)
			call("upload_part", 0, b[:maxArtifactPart+1], true)
			call("upload_part", 0, b[:maxArtifactPart], false)
			call("upload_part", 0, b[:maxArtifactPart], false)
			call("upload_part", 0, []byte("conflict"), true)
			call("upload_complete", 0, nil, true)
			call("upload_part", maxArtifactPart, b[maxArtifactPart:], false)
			call("upload_complete", 0, nil, false)
			call("upload_complete", 0, nil, false)
			dir := e.privateDirectory(s)
			path := filepath.Join(dir, aid+".apk")
			for p, mode := range map[string]os.FileMode{dir: 0700, path: 0600} {
				st, err := os.Stat(p)
				if err != nil || st.Mode().Perm() != mode {
					t.Fatal("private permissions", p, err)
				}
			}
			e.drivers.cfg.ArtifactDir = e.dataDir
			if _, err := e.drivers.installPath(path, s.Device); err == nil {
				t.Fatal("private file exposed via legacy path")
			}
			if _, err := api.Execute(context.Background(), "other", "mobile_app", map[string]any{"action": "install", "artifact_id": aid, "session_id": s.ID}); err == nil {
				t.Fatal("cross-project install")
			}
			installed := ""
			e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if len(args) >= 5 && args[2] == "install" {
					installed = args[4]
				}
				return []byte("Success"), nil
			}
			e.backend = e.drivers
			call("install", 0, nil, false)
			if installed != path {
				t.Fatal("device installer did not receive private file")
			}
			if err := os.WriteFile(path, bytes.Repeat([]byte{2}, len(b)), 0600); err != nil {
				t.Fatal(err)
			}
			call("install", 0, nil, true)
			execute(t, api, "p", "mobile_session", map[string]any{"session_id": s.ID, "action": "close"})
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("session directory retained")
			}
			e.drivers.command = func(context.Context, string, ...string) ([]byte, error) {
				return []byte("List of devices attached\nphone device model:Pixel_8\n"), nil
			}
			s = openFixture(t, e, "p")
			call("install", 0, nil, true)
			call("upload_part", 0, b[:1], true)
		})
	}
}

func TestUploadBoundaries(t *testing.T) {
	e, _ := fixture(t)
	s := openFixture(t, e, "p")
	b := []byte("not an APK")
	args := uploadArgs(s, "bad.ipa", b)
	reject := func() {
		t.Helper()
		if _, err := e.Execute(context.Background(), "p", "mobile_app", args); err == nil {
			t.Fatal("invalid upload accepted")
		}
	}
	reject()
	args["filename"] = "ok.apk"
	args["size_bytes"] = maxArtifactBytes + 1
	reject()
	args["size_bytes"] = len(b)
	aid := str(execute(t, e, "p", "mobile_app", args).(map[string]any), "artifact_id")
	args["size_bytes"] = maxArtifactBytes
	reject()
	args = map[string]any{"action": "upload_part", "artifact_id": aid, "session_id": s.ID, "offset": 0, "content_base64": base64.StdEncoding.EncodeToString(b)}
	execute(t, e, "p", "mobile_app", args)
	args["action"] = "upload_complete"
	reject()
	args["action"] = "upload_abort"
	execute(t, e, "p", "mobile_app", args)
	if strings.Contains(jsonText(summarizeArgs(args)), str(args, "content_base64")) {
		t.Fatal("upload contents in event")
	}
	args = uploadArgs(s, "test.apk", b)
	execute(t, e, "p", "mobile_app", args)
	if _, err := e.db.Exec("UPDATE mobile_sessions SET expires_at=1 WHERE id=?", s.ID); err != nil {
		t.Fatal(err)
	}
	e.reap()
	if _, err := os.Stat(e.privateDirectory(s)); !os.IsNotExist(err) {
		t.Fatal("expired upload remained")
	}
}

func TestPhysicalIPA(t *testing.T) {
	e, _ := fixture(t)
	s := openFixture(t, e, "p")
	s.Device = Device{Platform: "ios", Physical: true}
	b := testBundle(t, "Payload/Example.app/Info.plist")
	g := e.gate(s.DeviceID)
	v, err := e.uploadArtifact(context.Background(), g, s, uploadArgs(s, "test.ipa", b))
	if err != nil {
		t.Fatal(err)
	}
	aid := str(v.(map[string]any), "artifact_id")
	if err = os.WriteFile(filepath.Join(e.privateDirectory(s), aid+".part"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = e.uploadArtifact(context.Background(), g, s, map[string]any{"action": "upload_complete", "artifact_id": aid}); err != nil {
		t.Fatal(err)
	}
}
