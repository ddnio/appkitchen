package httpapi_test

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"appkitchen/engine"
)

func TestPublishedIframeBridgeAndCloneInChrome(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "浏览器发布测试")
	noError(t, err)
	const app = `<!doctype html>
<html><head></head><body><main>发布测试</main>
<script>
(async () => {
  const item = await db.add('tasks', {value: 'initial'});
  await db.update('tasks', item.id, {value: 'updated'});
  const row = await db.get('tasks', item.id);
  const rows = await db.query('tasks', { where: { value: 'updated' }, limit: 1 });
  if (row?.value !== 'updated' || rows[0]?.id !== item.id ||
      await db.count('tasks', { value: 'updated' }) !== 1 || await db.get('tasks', 'missing') !== null) {
    throw new Error('missing item');
  }
  try {
    await db.batch([
      {op: 'add', collection: 'results', data: {value: 'rollback'}},
      {op: 'remove', collection: 'tasks', id: item.id, if: { value: 'different' }}
    ]);
    throw new Error('missing condition failure');
  } catch (error) {
    if (error.code !== 'condition_failed' || error.op_index !== 1) throw error;
  }
  const result = await db.batch([
    {op: 'remove', collection: 'tasks', id: item.id},
    {op: 'add', collection: 'results', data: {value: 'bridge completed'}}
  ]);
  if (result.length !== 2 || result[0].id !== item.id || result[1].item.value !== 'bridge completed') {
    throw new Error('invalid batch results');
  }
  await db.add('results', {value: 'verified result envelope'});
})();
</script></body></html>`
	_, err = api.db.SaveVersion(id, engine.Version{Code: app, Spec: engine.Spec{AppName: "published"}})
	noError(t, err)
	slug, _, err := api.db.Publish(id, 1)
	noError(t, err)
	server := httptest.NewServer(api.h)
	defer server.Close()

	options := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	if path := os.Getenv("CHROME_PATH"); path != "" {
		options = append(options, chromedp.ExecPath(path))
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("CHROME_NO_SANDBOX")), "true") {
		options = append(options, chromedp.NoSandbox)
	}
	alloc, closeAlloc := chromedp.NewExecAllocator(context.Background(), options...)
	defer closeAlloc()
	browser, closeBrowser := chromedp.NewContext(alloc, chromedp.WithErrorf(t.Logf))
	defer closeBrowser()
	ctx, cancel := context.WithTimeout(browser, 20*time.Second)
	defer cancel()
	noError(t, chromedp.Run(ctx, chromedp.Navigate(server.URL+"/app/"+slug)))

	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		results, err := api.db.List("live_"+slug, "results")
		noError(t, err)
		if len(results) == 2 && results[0]["value"] == "bridge completed" && results[1]["value"] == "verified result envelope" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("iframe bridge timed out: %v", ctx.Err())
		case <-ticker.C:
		}
	}
	rows, err := api.db.List("live_"+slug, "tasks")
	noError(t, err)
	if len(rows) != 0 {
		t.Fatalf("iframe bridge remove left %+v", rows)
	}
	var path, owner string
	_, err = chromedp.RunResponse(ctx, chromedp.Click("#clone", chromedp.ByQuery))
	noError(t, err)
	noError(t, chromedp.Run(ctx,
		chromedp.Evaluate("location.pathname", &path),
		chromedp.Evaluate("localStorage.getItem('appkitchen_owner_id')", &owner),
	))
	cloneID := strings.TrimPrefix(path, "/p/")
	clone, err := api.db.Project(cloneID)
	noError(t, err)
	if cloneID == id || clone.Owner != owner || !strings.HasPrefix(owner, "own_") || clone.VersionCount != 1 {
		t.Fatalf("browser clone: %+v", clone)
	}
}
