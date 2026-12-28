package sftpfiles

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/adapter/sftpfile"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	"zoikonex/integration-ecosystem/internal/scheduler"
)

// File alarms (Closure 05 section 3, backend #192): missing, late, repeated or
// unusable MVNO-C files open an incident. Read-only, like the rest of the
// package.

const (
	mvnocProvider = "mvnoc_sftp"
	// lateAfterDays: on 2026-12-28 06:43 UTC the newest report was for
	// 2026-12-26, so two days behind is normal and three is late.
	lateAfterDays = 2
	// gapDays is how far back a missing day is looked for.
	gapDays = 7
	// failuresBeforeAlarm: one failed read may be a dropped connection.
	failuresBeforeAlarm = 2
	checkTimeout        = 5 * time.Minute
)

// FileProblem is one incident to open.
type FileProblem struct {
	Severity    string
	Title       string
	Description string
	// Lasting: the file stays on the server whatever we do, so once reported it
	// is not opened again after someone resolves it.
	Lasting bool
}

// CheckFiles looks at one connector's daily line reports and SIM order files.
// An error means the files could not be read, so nothing is known about them.
func (u *Usecase) CheckFiles(ctx context.Context, connectorID string, now time.Time) ([]FileProblem, error) {
	ep, err := u.endpoint(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	entries, err := u.server.List(ctx, *ep, reportFolder)
	if err != nil {
		return nil, err
	}
	out, err := u.checkReports(ctx, *ep, lineReports(entries), now)
	if err != nil {
		return nil, err
	}
	if entries, err = u.server.List(ctx, *ep, simFolder); err != nil {
		return nil, err
	}
	repeated, err := u.repeatedSIMFiles(ctx, *ep, entries)
	return append(out, repeated...), err
}

func (u *Usecase) checkReports(ctx context.Context, ep sftpfile.Endpoint, reports []reportFile, now time.Time) ([]FileProblem, error) {
	if len(reports) == 0 {
		return []FileProblem{{Severity: "P2", Title: "No daily line report on the file server",
			Description: "The folder " + reportFolder + " holds no DSR_<account>_<date>.csv file. SIM import and the line list are refused until there is one. Ask MVNO-C."}}, nil
	}
	var out []FileProblem
	today := now.UTC().Truncate(24 * time.Hour)
	newest := reports[len(reports)-1]
	date := newest.day.Format(time.DateOnly)
	switch {
	case newest.day.Before(today.AddDate(0, 0, -lateAfterDays)):
		out = append(out, FileProblem{Severity: "P2", Title: "Daily line report is late",
			Description: fmt.Sprintf("The newest report is for %s. Up to %d days behind is normal. Do not import SIMs against it: a SIM put on a line since then would look free. Ask MVNO-C.", date, lateAfterDays)})
	case newest.day.After(today.AddDate(0, 0, 1)):
		out = append(out, FileProblem{Severity: "P2", Title: "Daily line report has a future date",
			Description: fmt.Sprintf("The newest report is named for %s. It is taken as the newest until then, so later reports are not used. Ask MVNO-C.", date)})
	}

	have := make(map[time.Time]bool, len(reports))
	for _, r := range reports {
		have[r.day] = true
	}
	for day := newest.day.AddDate(0, 0, -1); day.After(reports[0].day) && !day.Before(today.AddDate(0, 0, -gapDays)); day = day.AddDate(0, 0, -1) {
		if !have[day] {
			out = append(out, FileProblem{Severity: "P3", Lasting: true, Title: "Daily line report missing for " + day.Format(time.DateOnly),
				Description: "Reports exist for days before and after it. Ask MVNO-C to deliver it."})
		}
	}

	report, err := u.readLineReport(ctx, ep, newest)
	if errors.Is(err, ErrNoLineReport) {
		return append(out, FileProblem{Severity: "P2", Title: "Daily line report cannot be used",
			Description: fmt.Sprintf("The report for %s was refused: %v. SIM import and the line list are refused until it is corrected.", date, err)}), nil
	}
	if err != nil {
		return nil, err
	}
	// Every row carries its usage date, so two days are never the same file. A
	// report with no lines may be.
	if len(reports) > 1 && report.Lines > 0 {
		before := reports[len(reports)-2]
		earlier, err := u.server.Read(ctx, ep, path.Join(reportFolder, before.name), maxSIMFile)
		if err != nil {
			return nil, err
		}
		if earlier.SHA256 == report.SHA256 {
			out = append(out, FileProblem{Severity: "P2", Lasting: true, Title: "Daily line report repeated for " + date,
				Description: fmt.Sprintf("%s has the same content as %s, so it is old data under a new date. Do not import SIMs against it. Ask MVNO-C.", newest.name, before.name)})
		}
	}
	return out, nil
}

// repeatedSIMFiles finds the same SIM order delivered under two names. MVNO-C
// puts each order as .csv and .txt, which is one delivery. Only files of equal
// size are read, and only their hashes are compared.
func (u *Usecase) repeatedSIMFiles(ctx context.Context, ep sftpfile.Endpoint, entries []sftpfile.Entry) ([]FileProblem, error) {
	seen := map[string]bool{}
	bySize := map[int64][]string{}
	var sizes []int64
	for _, e := range entries { // sorted by name, so .csv comes before .txt
		ext := strings.ToLower(path.Ext(e.Name))
		order := strings.TrimSuffix(e.Name, path.Ext(e.Name))
		if e.IsDir || e.Size == 0 || (ext != ".csv" && ext != ".txt") || seen[order] {
			continue
		}
		seen[order] = true
		if bySize[e.Size] == nil {
			sizes = append(sizes, e.Size)
		}
		bySize[e.Size] = append(bySize[e.Size], e.Name)
	}
	var out []FileProblem
	for _, size := range sizes {
		if len(bySize[size]) < 2 {
			continue
		}
		first := map[string]string{}
		for _, name := range bySize[size] {
			f, err := u.server.Read(ctx, ep, path.Join(simFolder, name), maxSIMFile)
			if err != nil {
				return nil, err
			}
			if earlier, ok := first[f.SHA256]; ok {
				out = append(out, FileProblem{Severity: "P3", Lasting: true, Title: fmt.Sprintf("SIM order file delivered twice (%.12s)", f.SHA256),
					Description: fmt.Sprintf("%s and %s have the same content. Import one of them only, and ask MVNO-C whether an order is missing.", earlier, name)})
				continue
			}
			first[f.SHA256] = name
		}
	}
	return out, nil
}

// WatchStore lists the connectors to check and opens incidents.
type WatchStore interface {
	ConnectorsOfProvider(ctx context.Context, connectorType, providerName string) ([]connector.Connector, error)
	IncidentRecorded(ctx context.Context, tenantID, partnerName, title string) (bool, error)
	scheduler.OnceIncidentRaiser
}

// Watcher runs CheckFiles for every tenant's MVNO-C file connector.
type Watcher struct {
	files    *Usecase
	store    WatchStore
	logger   *slog.Logger
	now      func() time.Time
	failures map[string]int // consecutive failed reads by connector
}

// NewWatcher builds the watcher.
func NewWatcher(files *Usecase, store WatchStore, logger *slog.Logger) *Watcher {
	return &Watcher{files: files, store: store, logger: logger, now: time.Now, failures: map[string]int{}}
}

// Start checks once immediately and then on every interval until ctx ends.
func (w *Watcher) Start(ctx context.Context, interval time.Duration) {
	w.Check(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.Check(ctx)
		}
	}
}

// Check looks at every connector once.
func (w *Watcher) Check(ctx context.Context) {
	conns, err := w.store.ConnectorsOfProvider(ctx, connector.ConnectorTypeSFTP, mvnocProvider)
	if err != nil {
		w.logger.ErrorContext(ctx, "file alarms: list connectors", slog.String("error", err.Error()))
		return
	}
	for _, c := range conns {
		w.checkOne(context.WithValue(ctx, postgres.TenantIDKey, c.TenantID), c)
	}
}

func (w *Watcher) checkOne(ctx context.Context, c connector.Connector) {
	log := w.logger.With(slog.String("tenant_id", c.TenantID), slog.String("connector_id", c.ConnectorID))
	readCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	problems, err := w.files.CheckFiles(readCtx, c.ConnectorID, w.now())
	cancel()
	switch {
	case ctx.Err() != nil:
		return // shutting down
	case err == nil:
		delete(w.failures, c.ConnectorID)
	case errors.Is(err, ErrNoCredential), errors.Is(err, ErrNotUsable), errors.Is(err, ErrNotPinned), errors.Is(err, ErrNotFound), errors.Is(err, ErrStoreUnavailable):
		// Setup not finished, or the credential store is down, which has its own
		// alert (RUNBOOK 7.5).
		log.WarnContext(ctx, "file alarms: files not checked", slog.String("error", err.Error()))
		return
	case errors.Is(err, sftpfile.ErrHostKeyMismatch):
		problems = []FileProblem{{Severity: "P1", Title: "File server presents another host key",
			Description: "The login was not sent. Do not change the pinned key before MVNO-C confirms the new one (RUNBOOK 8.9)."}}
	default:
		w.failures[c.ConnectorID]++
		log.WarnContext(ctx, "file alarms: read failed", slog.Int("in_a_row", w.failures[c.ConnectorID]), slog.String("error", err.Error()))
		if w.failures[c.ConnectorID] < failuresBeforeAlarm {
			return
		}
		problems = []FileProblem{{Severity: "P2", Title: "Files cannot be read from the file server",
			Description: fmt.Sprintf("%d checks in a row failed, the last with: %v. Missing or late files cannot be noticed until this is fixed (RUNBOOK 8.9).", w.failures[c.ConnectorID], err)}}
	}
	for _, p := range problems {
		w.raise(ctx, log, c, p)
	}
}

func (w *Watcher) raise(ctx context.Context, log *slog.Logger, c connector.Connector, p FileProblem) {
	title := scheduler.ConnectorTitle(p.Title, c.ConnectorName, c.ConnectorID)
	if p.Lasting {
		known, err := w.store.IncidentRecorded(ctx, c.TenantID, c.ProviderName, title)
		if err != nil {
			log.ErrorContext(ctx, "file alarms: read incidents", slog.String("error", err.Error()))
			return
		}
		if known {
			return
		}
	}
	opened, err := w.store.RaiseIncidentOnce(ctx, c.TenantID, c.ProviderName, p.Severity, title, p.Description)
	if err != nil {
		log.ErrorContext(ctx, "file alarms: raise incident", slog.String("title", title), slog.String("error", err.Error()))
	} else if opened {
		log.WarnContext(ctx, "file alarm raised", slog.String("severity", p.Severity), slog.String("title", title))
	}
}
