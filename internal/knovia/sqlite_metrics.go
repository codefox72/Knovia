package knovia

import (
	"database/sql"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Report counts for the whole interval and quantiles for its last 128 observations.
// Keys come from ServeMux patterns or fixed transaction names.
type sqliteMetrics struct {
	mu             sync.Mutex
	start          time.Time
	reader, writer sql.DBStats
	operations     map[string]*operationTiming
}

type operationTiming struct {
	samples [128]time.Duration
	count   int
	status  map[int]int
}

func (s *Server) observe(name string, status int, elapsed time.Duration) {
	m := &s.metrics
	m.mu.Lock()
	now := time.Now()
	if m.operations == nil {
		m.operations = make(map[string]*operationTiming)
		m.start = now
		m.reader, m.writer = s.readers.Stats(), s.db.Stats()
	}
	op := m.operations[name]
	if op == nil {
		op = &operationTiming{status: make(map[int]int)}
		m.operations[name] = op
	}
	op.samples[op.count%len(op.samples)] = elapsed
	op.count++
	if status != 0 {
		op.status[status]++
	}
	if now.Sub(m.start) < time.Minute {
		m.mu.Unlock()
		return
	}
	reader, writer := s.readers.Stats(), s.db.Stats()
	oldReader, oldWriter, operations := m.reader, m.writer, m.operations
	m.start, m.reader, m.writer, m.operations = now, reader, writer, make(map[string]*operationTiming)
	m.mu.Unlock()
	log.Printf("sqlite pool waits writer=%d duration=%s reader=%d duration=%s", writer.WaitCount-oldWriter.WaitCount, writer.WaitDuration-oldWriter.WaitDuration, reader.WaitCount-oldReader.WaitCount, reader.WaitDuration-oldReader.WaitDuration)
	for name, op := range operations {
		timings := op.samples[:min(len(op.samples), op.count)]
		slices.Sort(timings)
		log.Printf("%s count=%d p95=%s p99=%s status=%v", name, op.count, timings[(95*len(timings)-1)/100], timings[(99*len(timings)-1)/100], op.status)
	}
}

// Start the timer after acquisition so pool queueing stays separate.
func (s *Server) timedWrite(r *http.Request) (*sql.Tx, func(), error) {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return nil, nil, err
	}
	start := time.Now()
	finish := sync.OnceFunc(func() {
		tx.Rollback()
		s.observe("transaction "+r.Pattern, 0, time.Since(start))
	})
	return tx, finish, nil
}
