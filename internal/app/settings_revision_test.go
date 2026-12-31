package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

func TestSettingsConcurrentCommitRevisions(t *testing.T) {
	m, a, cfg := managerFixture(t)
	const path = "/__linkgate/v1/settings"
	type response struct {
		Revision string   `json:"revision"`
		Pending  []string `json:"pending_restart"`
		Saved    Settings `json:"settings"`
		Active   Settings `json:"active_settings"`
	}
	decode := func(w *httptest.ResponseRecorder) (response, error) {
		var r response
		if w.Code != http.StatusOK {
			return r, fmt.Errorf("unexpected HTTP %d: %s", w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
			return r, err
		}
		if r.Revision == "" || r.Pending == nil {
			return r, fmt.Errorf("missing revision or pending array: %s", w.Body.String())
		}
		return r, nil
	}
	initial, err := decode(adminRequest(a, http.MethodGet, path, ""))
	if err != nil || initial.Revision != getRevisionSnapshot(t, a).Revision {
		t.Fatalf("invalid initial settings snapshot: revision=%q, %v", initial.Revision, err)
	}

	const writes = 24
	type receipt struct {
		response
		index int
		err   error
	}
	start := make(chan struct{})
	results := make(chan receipt, writes)
	var wg sync.WaitGroup
	observed := make(chan receipt, 2)
	var reads []response
	wg.Go(func() {
		<-start
		defer close(observed)
		for i := 0; i < writes; i++ {
			w := adminRequest(a, http.MethodGet, path, "")
			r, err := decode(w)
			if err == nil && (w.Header().Get("ETag") != r.Revision || w.Header().Get("Cache-Control") != "no-store") {
				err = fmt.Errorf("inconsistent settings headers: %v", w.Header())
			}
			observed <- receipt{response: r, err: err}
		}
	})
	for i := 1; i <= writes; i++ {
		wg.Go(func() {
			<-start
			// Every request sets both values, so its own pending result does not
			// depend on the order in which the writer lock admits requests.
			format := cfg.Log.Format
			if i%2 == 1 {
				format = "json"
			}
			body := fmt.Sprintf(`{"log":{"format":%q,"ring_size":%d}}`, format, cfg.Log.RingSize+i)
			r, err := decode(adminRequest(a, http.MethodPut, path, body))
			results <- receipt{response: r, index: i, err: err}
		})
	}
	close(start)
	for r := range observed {
		if r.err != nil {
			t.Error(r.err)
		} else {
			reads = append(reads, r.response)
		}
	}
	wg.Wait()
	close(results)
	byRevision := map[string]int{initial.Revision: 0}
	wantPending := func(i int) []string {
		if i%2 == 1 {
			return []string{"log.format"}
		}
		return []string{}
	}
	for r := range results {
		if r.err != nil {
			t.Error(r.err)
			continue
		}
		if _, duplicate := byRevision[r.Revision]; duplicate || !reflect.DeepEqual(r.Pending, wantPending(r.index)) {
			t.Errorf("PUT %d reported another commit: revision=%q pending=%v", r.index, r.Revision, r.Pending)
		}
		byRevision[r.Revision] = r.index
	}
	final, err := decode(adminRequest(a, http.MethodGet, path, ""))
	if err != nil {
		t.Fatal(err)
	}
	reads = append(reads, final)
	for _, r := range reads {
		i, known := byRevision[r.Revision]
		format := cfg.Log.Format
		if i%2 == 1 {
			format = "json"
		}
		if !known || !reflect.DeepEqual(r.Pending, wantPending(i)) || r.Saved.Log.RingSize != cfg.Log.RingSize+i || r.Active.Log.RingSize != r.Saved.Log.RingSize || r.Saved.Log.Format != format || r.Active.Log.Format != cfg.Log.Format {
			t.Errorf("GET mixed config generations: revision=%q pending=%v saved=%+v active=%+v", r.Revision, r.Pending, r.Saved.Log, r.Active.Log)
		}
	}
	disk, err := Load(m.path)
	if err != nil || disk.Log.RingSize != final.Saved.Log.RingSize || disk.Log.Format != final.Saved.Log.Format {
		t.Fatalf("final settings snapshot does not match disk: %v", err)
	}
	expectCode(t, configAPIRequest(a, http.MethodPut, path, `{"log":{"format":"json"}}`, "application/json", initial.Revision), http.StatusPreconditionFailed)
	w := configAPIRequest(a, http.MethodPut, path, `{"log":{"format":"json"}}`, "application/json", final.Revision)
	updated, err := decode(w)
	if err != nil || updated.Revision == final.Revision || updated.Revision != getRevisionSnapshot(t, a).Revision || !reflect.DeepEqual(updated.Pending, []string{"log.format"}) {
		t.Fatalf("current conditional PUT returned an invalid commit receipt: %s; %v", w.Body.String(), err)
	}
}
