package infrastructure

import (
	"sync"

	"stackyrd/pkg/logger"
	"stackyrd/pkg/utils"
)

// WorkerPool manages a pool of goroutines for executing async operations
type WorkerPool struct {
	workers  int
	jobQueue chan func()
	stopChan chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
	logger   *logger.Logger
}

// NewWorkerPool creates a new worker pool. An optional logger enables
// structured panic logging; without one, panics log to stderr.
func NewWorkerPool(workers int, log ...*logger.Logger) *WorkerPool {
	if workers < 1 {
		workers = 1
	}
	var l *logger.Logger
	if len(log) > 0 {
		l = log[0]
	}
	return &WorkerPool{
		workers:  workers,
		jobQueue: make(chan func(), workers*10),
		stopChan: make(chan struct{}),
		logger:   l,
	}
}

// Start starts the worker pool
func (wp *WorkerPool) Start() {
	for i := 0; i < wp.workers; i++ {
		wp.wg.Add(1)
		go wp.worker()
	}
}

// Stop stops the worker pool. Workers finish any in-flight job and drain
// remaining queued jobs before exiting — no jobs are dropped.
func (wp *WorkerPool) Stop() {
	wp.stopOnce.Do(func() {
		close(wp.stopChan)
		wp.wg.Wait()
	})
}

func (wp *WorkerPool) Submit(job func()) {
	select {
	case wp.jobQueue <- job:
		return
	case <-wp.stopChan:
		return
	default:
	}
	go utils.GoSafe(wp.logger, job)
}

// SubmitOrDrop attempts to submit a job without blocking.  Returns false
// if the queue is full and the job was dropped.
func (wp *WorkerPool) SubmitOrDrop(job func()) bool {
	select {
	case wp.jobQueue <- job:
		return true
	case <-wp.stopChan:
		return false
	default:
		return false
	}
}

func (wp *WorkerPool) worker() {
	defer wp.wg.Done()

	for {
		select {
		case job := <-wp.jobQueue:
			utils.GoSafe(wp.logger, job)
		case <-wp.stopChan:
			// Drain remaining queued jobs before exiting so shutdown does not
			// silently discard accepted work.
			for {
				select {
				case job := <-wp.jobQueue:
					utils.GoSafe(wp.logger, job)
				default:
					return
				}
			}
		}
	}
}

// Close closes the worker pool. Jobs submitted after Close are dropped,
// never blocked on.
func (wp *WorkerPool) Close() {
	wp.Stop()
}
