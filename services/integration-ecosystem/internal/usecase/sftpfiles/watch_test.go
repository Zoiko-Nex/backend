package sftpfiles

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/adapter/sftpfile"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

var checkedAt = time.Date(2026, 12, 28, 6, 43, 0, 0, time.UTC)

// folderServer serves files by path; each file's content is also its hash.
type folderServer struct {
	files map[string]string
	err   error
	reads int
}

func (s *folderServer) List(_ context.Context, _ sftpfile.Endpoint, dir string) ([]sftpfile.Entry, error) {
	var out []sftpfile.Entry
	for p, data := range s.files {
		if path.Dir(p) == dir {
			out = append(out, sftpfile.Entry{Name: path.Base(p), Size: int64(len(data))})
		}
	}
	return out, s.err
}
func (s *folderServer) Read(_ context.Context, _ sftpfile.Endpoint, file string, _ int64) (*sftpfile.File, error) {
	s.reads++
	return &sftpfile.File{Path: file, SHA256: s.files[file], Data: []byte(s.files[file])}, nil
}
func (s *folderServer) Preview(context.Context, sftpfile.Endpoint, string, int) (*sftpfile.Preview, error) {
	return nil, errors.New("not used")
}

func watched(s FileServer) *Usecase {
	return New(fakeConnectors{c: sftpConnector()}, &fakeCreds{cred: &domcred.Credential{Username: "u", Password: "p"}}, "zoikonex", s)
}

// reportsFor builds one good report per day, each with that day's date.
func reportsFor(days ...string) map[string]string {
	files := map[string]string{}
	for _, d := range days {
		files["subscriber_report/DSR_47_"+strings.ReplaceAll(d, "-", "")+".csv"] = reportHeader + strings.Replace(reportLine, "2026-12-26", d, 1)
	}
	return files
}

func with(files map[string]string, more ...string) map[string]string {
	for i := 0; i < len(more); i += 2 {
		files[more[i]] = more[i+1]
	}
	return files
}

func TestUnitCheckFiles(t *testing.T) {
	const r26, r27 = "subscriber_report/DSR_47_20261226.csv", "subscriber_report/DSR_47_20261227.csv"
	for name, c := range map[string]struct {
		files map[string]string
		want  string // titles, joined
	}{
		"as seen on 28 Dec":        {reportsFor("2026-12-24", "2026-12-25", "2026-12-26"), ""},
		"nothing delivered":        {map[string]string{"subscriber_report/readme.txt": "x"}, "No daily line report on the file server"},
		"three days behind":        {reportsFor("2026-12-24", "2026-12-25"), "Daily line report is late"},
		"future date":              {reportsFor("2026-12-30"), "Daily line report has a future date"},
		"a day missing":            {reportsFor("2026-12-24", "2026-12-26"), "Daily line report missing for 2026-12-25"},
		"gap before the look-back": {reportsFor("2026-12-01", "2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24", "2026-12-25", "2026-12-26"), ""},
		"cut short":                {with(reportsFor("2026-12-26"), r26, reportHeader+"2026-12-26,555\n"), "Daily line report cannot be used"},
		"old data, new date":       {with(reportsFor("2026-12-26"), r27, reportHeader+reportLine), "Daily line report repeated for 2026-12-27"},
		"two empty reports":        {map[string]string{r26: reportHeader, r27: reportHeader}, ""},
		"one order as csv and txt": {with(reportsFor("2026-12-26"), "sim_out/a.csv", "same", "sim_out/a.txt", "same"), ""},
		"same size, other SIMs":    {with(reportsFor("2026-12-26"), "sim_out/a.csv", "one1", "sim_out/b.csv", "two2"), ""},
		"one order twice":          {with(reportsFor("2026-12-26"), "sim_out/a.csv", "same", "sim_out/b.csv", "same"), "SIM order file delivered twice (same)"},
	} {
		problems, err := watched(&folderServer{files: c.files}).CheckFiles(context.Background(), "c1", checkedAt)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var titles []string
		for _, p := range problems {
			titles = append(titles, p.Title)
		}
		if got := strings.Join(titles, "; "); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestUnitCheckFilesReadsNoSIMFileWithoutNeed(t *testing.T) {
	s := &folderServer{files: with(reportsFor("2026-12-26"), "sim_out/a.csv", "one", "sim_out/b.csv", "longer")}
	if _, err := watched(s).CheckFiles(context.Background(), "c1", checkedAt); err != nil || s.reads != 1 {
		t.Fatalf("%d reads, %v: want the line report only", s.reads, err)
	}
}

type watchStore struct {
	raised   []string // severity, title and tenant
	open     map[string]bool
	recorded map[string]bool
}

func (s *watchStore) ConnectorsOfProvider(_ context.Context, typ, provider string) ([]connector.Connector, error) {
	if typ != "MFT_SFTP" || provider != "mvnoc_sftp" {
		return nil, errors.New("unexpected provider")
	}
	return []connector.Connector{*sftpConnector()}, nil
}
func (s *watchStore) IncidentRecorded(_ context.Context, _, _, title string) (bool, error) {
	return s.recorded[title], nil
}
func (s *watchStore) RaiseIncidentOnce(_ context.Context, tenant, _, severity, title, _ string) (bool, error) {
	if s.open[title] {
		return false, nil
	}
	s.open[title], s.recorded[title] = true, true
	s.raised = append(s.raised, severity+" "+tenant+" "+strings.Split(title, " — ")[0])
	return true, nil
}

func newWatch(s FileServer, creds *fakeCreds) (*Watcher, *watchStore) {
	store := &watchStore{open: map[string]bool{}, recorded: map[string]bool{}}
	u := New(fakeConnectors{c: sftpConnector()}, creds, "zoikonex", s)
	w := NewWatcher(u, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.now = func() time.Time { return checkedAt }
	return w, store
}

func TestUnitWatcherRaisesAgainOnlyWhatCanBeFixed(t *testing.T) {
	login := &fakeCreds{cred: &domcred.Credential{Username: "u", Password: "p"}}
	w, store := newWatch(&folderServer{files: reportsFor("2026-12-22", "2026-12-24")}, login)
	w.Check(context.Background())
	w.Check(context.Background())
	if got := strings.Join(store.raised, "; "); got != "P2 t1 Daily line report is late; P3 t1 Daily line report missing for 2026-12-23" {
		t.Fatalf("raised %q", got)
	}
	store.open = map[string]bool{} // both resolved, nothing changed on the server
	w.Check(context.Background())
	if len(store.raised) != 3 || !strings.HasSuffix(store.raised[2], "is late") {
		t.Fatalf("raised %q: want only the late report again", store.raised)
	}
}

func TestUnitWatcherReadFailures(t *testing.T) {
	login := &fakeCreds{cred: &domcred.Credential{Username: "u", Password: "p"}}
	s := &folderServer{files: reportsFor("2026-12-26"), err: errors.New("connection reset")}
	w, store := newWatch(s, login)
	w.Check(context.Background())
	s.err = nil
	w.Check(context.Background()) // recovered: the count starts again
	s.err = errors.New("connection reset")
	w.Check(context.Background())
	if len(store.raised) != 0 {
		t.Fatalf("one failure raised %q", store.raised)
	}
	w.Check(context.Background())
	if len(store.raised) != 1 || !strings.Contains(store.raised[0], "P2 t1 Files cannot be read") {
		t.Fatalf("two in a row raised %q", store.raised)
	}

	w, store = newWatch(&folderServer{err: sftpfile.ErrHostKeyMismatch}, login)
	w.Check(context.Background())
	if len(store.raised) != 1 || !strings.HasPrefix(store.raised[0], "P1") {
		t.Fatalf("another host key raised %q, want a P1 at once", store.raised)
	}

	for name, creds := range map[string]*fakeCreds{"no login yet": {}, "store down": {err: errors.New("sealed")}} {
		w, store = newWatch(&folderServer{}, creds)
		w.Check(context.Background())
		w.Check(context.Background())
		if len(store.raised) != 0 {
			t.Errorf("%s: raised %q", name, store.raised)
		}
	}
}
