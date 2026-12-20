package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppleUploadXcode27Receipt(t *testing.T) {
	const uuid = "d02f1791-922c-43ad-aab3-c54c6edc910d"
	const receipt = `Running altool...

UPLOAD SUCCEEDED with no errors
Delivery UUID: ` + uuid + `
Transferred 123 bytes
==========================================
{
 "details": { "delivery-uuid": "` + uuid + `" },
 "success-message": "No errors uploading archive"
}
`
	const log = "stage verify-signature passed\n+ xcrun altool --upload-package /build/Test.ipa\n" + receipt
	if got := appleDeliveryID([]byte(receipt)); got != uuid {
		t.Fatalf("new receipt %q", got)
	}
	if got := retainedAppleReceipt([]byte(log)); got != uuid {
		t.Fatalf("retained receipt %q", got)
	}
	for _, s := range []string{receipt, log + "garbage", strings.Replace(log, uuid, "unrelated", 1), strings.Replace(log, "success-message", "error", 1)} {
		if retainedAppleReceipt([]byte(s)) != "" {
			t.Fatal("accepted inconsistent receipt")
		}
	}
	dir := t.TempDir()
	j := runnerJob{Response: runnerJobResponse{Status: "failed", Error: missingAppleReceipt}, LogPath: filepath.Join(dir, "log"), ArtifactPath: filepath.Join(dir, "artifact")}
	if err := os.WriteFile(j.LogPath, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	recoverAppleRunnerReceipt(&j)
	if j.Response.Status != "failed" {
		t.Fatal("recovered without artifact")
	}
	if err := os.WriteFile(j.ArtifactPath, []byte("artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	j.Response.Error = "archive failed"
	recoverAppleRunnerReceipt(&j)
	if j.Response.Status != "failed" {
		t.Fatal("recovered unrelated failure")
	}
	j.Response.Error = missingAppleReceipt
	recoverAppleRunnerReceipt(&j)
	if j.Response.Status != "succeeded" || !j.Response.ArtifactReady || j.Response.DeliveryID != uuid || j.Response.Error != "" {
		t.Fatal(j.Response)
	}
}

func TestAppleUploadVerifiedBuild(t *testing.T) {
	raw := `{"data":[{"id":"delivery","attributes":{"version":"7","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"id":"beta"}}}}],"included":[{"id":"beta","type":"preReleaseVersions","attributes":{"version":"1.0.1","platform":"IOS"}}]}`
	target := mobileTargetConfig{VersionName: "1.0.1", BuildNumber: "7"}
	if validatedAppleUploadID([]byte(raw), target, "IOS") != "delivery" {
		t.Fatal("missing verified delivery")
	}
	for _, bad := range []string{"VALID", "IOS", "beta", "1.0.1", "7", "preReleaseVersions"} {
		if validatedAppleUploadID([]byte(strings.Replace(raw, bad, "different", 1)), target, "IOS") != "" {
			t.Fatalf("ignored %s", bad)
		}
	}
}
