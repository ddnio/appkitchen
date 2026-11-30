package main

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/store/sqlitestore"
)

func TestLoopbackChromeUsesAndCleansSQLite(t *testing.T) {
	db, err := sqlitestore.Open(filepath.Join(t.TempDir(), "verify.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	profile, err := createChromeProfile(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = profile.close() })
	v, err := startVerifier(db, profile.path())
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	response, err := http.Post("http://"+v.server.Addr+"/api/db/dev_private/_batch", "application/json",
		strings.NewReader(`{"ops":[{"op":"add","collection":"tasks","data":{}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("loopback accepted a write outside an active verification scope: %d", response.StatusCode)
	}
	html := `<!doctype html>
<html><head><meta charset="utf-8"></head><body>
<main><p>应用</p><button data-testid="add">添加</button><p data-testid="result"></p></main>
<script>
const render = async () => {
  const selected = await db.query("tasks", {where: {active: true}, sort: {rank: "desc"}, limit: 1});
  const item = selected[0] ? await db.get("tasks", selected[0].id) : null;
  const count = await db.count("logs", {event: "added"});
  document.querySelector('[data-testid="result"]').textContent = item ? item.label + " · " + count : "";
};
document.querySelector('[data-testid="add"]').addEventListener("click", async () => {
  await db.batch([
    {op: "add", collection: "tasks", data: {label: "SQLite 持久化", active: true, rank: 10}},
    {op: "add", collection: "tasks", data: {label: "低排序", active: true, rank: 2}},
    {op: "add", collection: "tasks", data: {label: "非匹配", active: "true", rank: 100}},
    {op: "add", collection: "logs", data: {event: "added"}},
    {op: "add", collection: "logs", data: {event: "other"}}
  ]);
  try {
    await db.batch([
      {op: "add", collection: "logs", data: {event: "added"}},
      {op: "remove", collection: "tasks", id: "missing"}
    ]);
    throw new Error("batch should have failed");
  } catch (error) {
    if (!error.message.includes("记录不存在")) throw error;
  }
  await render();
});
void render();
</script></body></html>`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	report, err := v.Run(ctx, engine.VerifyInput{
		HTML: html, AppPrefix: "verify-run_loopback", TestIDMode: true, StaticTestIDs: []string{"add", "result"},
		Checks: []engine.Check{{ID: "A1", Steps: []engine.Step{
			{"op": "click", "target": map[string]any{"testid": "add"}},
			{"op": "reload"},
			{"op": "expect_text", "value": "SQLite 持久化 · 1"},
			{"op": "expect_no_error"},
		}}},
	})
	if err != nil || !report.Passed(1) {
		t.Fatalf("Chrome report %+v checks %+v, %v", report.Load, report.Checks, err)
	}
	if _, err := png.DecodeConfig(bytes.NewReader(report.Screenshot)); err != nil {
		t.Fatalf("verification screenshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(profile.path(), "Local State")); err != nil {
		t.Fatalf("Chrome did not use the managed profile: %v", err)
	}
	colls, err := db.Collections("verify_run_loopback-A1")
	if err != nil || len(colls) != 0 {
		t.Fatalf("verification namespace after cleanup %+v, %v", colls, err)
	}
}
