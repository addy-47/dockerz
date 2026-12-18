package builder

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/addy-47/dockerz/internal/config"
	"github.com/addy-47/dockerz/internal/logging"
)

// PushManager handles throttled and retried Docker image pushes
type PushManager struct {
	config        *config.Config
	maxConcurrent int
	semaphore     chan struct{}
	retryDelay    time.Duration
	maxRetries    int
	pushQueue     chan PushTask
	wg            sync.WaitGroup
	logger        *logging.Logger
	// liveDisplay is true when the in-place ANSI display owns the terminal.
	// Push output must then stay off stdout/stderr to keep the display intact.
	liveDisplay bool
}

// PushTask represents a single push operation
type PushTask struct {
	ImageName   string
	ServicePath string
	ResultChan  chan<- PushResult
}

// PushResult represents the result of a push operation
type PushResult struct {
	ImageName  string
	Status     string
	Output     string
	RetryCount int
}

// NewPushManager creates a new push manager
func NewPushManager(cfg *config.Config, maxConcurrent int) *PushManager {
	if maxConcurrent <= 0 {
		maxConcurrent = 2 // Default to 2 concurrent pushes
	}

	return &PushManager{
		config:        cfg,
		maxConcurrent: maxConcurrent,
		semaphore:     make(chan struct{}, maxConcurrent),
		retryDelay:    5 * time.Second,
		maxRetries:    3,
		pushQueue:     make(chan PushTask, 100), // Buffered channel for push tasks
	}
}

// SetLogger sets the logger for the push manager
func (pm *PushManager) SetLogger(logger *logging.Logger) {
	pm.logger = logger
}

// Start starts the push manager workers
func (pm *PushManager) Start() {
	for i := 0; i < pm.maxConcurrent; i++ {
		pm.wg.Add(1)
		go pm.worker(i)
	}
}

// Stop stops the push manager and waits for all pushes to complete
func (pm *PushManager) Stop() {
	close(pm.pushQueue)
	pm.wg.Wait()
}

// worker processes push tasks with retry logic
func (pm *PushManager) worker(workerID int) {
	defer pm.wg.Done()

	for task := range pm.pushQueue {
		result := pm.pushWithRetry(task)

		// Send result back
		if task.ResultChan != nil {
			task.ResultChan <- result
		}
	}
}

// pushWithRetry attempts to push an image with retry logic
func (pm *PushManager) pushWithRetry(task PushTask) PushResult {
	var result PushResult
	result.ImageName = task.ImageName

	for attempt := 1; attempt <= pm.maxRetries; attempt++ {
		if pm.logger != nil {
			pm.logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Attempt %d/%d: Pushing image: %s", attempt, pm.maxRetries, task.ImageName))
		}

		pushCmd := exec.Command("docker", "push", task.ImageName)

		// Capture push output into the buffer (for build.log on failure).
		// Tee to the terminal only when no live display is active: the display
		// writes ANSI cursor save/restore to stderr, so raw push lines would
		// corrupt it. In display mode the captured output goes to the logger.
		var pushBuf tailBuffer
		if pm.liveDisplay {
			pushCmd.Stdout = &pushBuf
			pushCmd.Stderr = &pushBuf
		} else {
			pushCmd.Stdout = io.MultiWriter(os.Stdout, &pushBuf)
			pushCmd.Stderr = io.MultiWriter(os.Stderr, &pushBuf)
		}

		// Hold the semaphore only around the actual push attempt, not during
		// retry sleep. Acquire/release pair per attempt: release is unconditional
		// immediately after Run(), before any return/continue below. Capacity
		// equals the worker count today, so it bounds nothing extra; the pairing
		// stays correct if workers and capacity are ever decoupled.
		pm.semaphore <- struct{}{}
		err := pushCmd.Run()
		<-pm.semaphore

		// In display mode the raw output was withheld from the terminal, so
		// keep it in build.log instead of losing it. Debug is file-only on the
		// console (INFO minimum), so it cannot disturb the display either.
		if pm.liveDisplay && pushBuf.Len() > 0 && logger != nil {
			logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Push output for %s: %s", task.ImageName, strings.TrimSpace(pushBuf.String())))
		}

		if err != nil {
			result.Status = "failed"
			// Capture actual Docker stderr/stdout output (not just Go exit error)
			if pushBuf.Len() > 0 {
				result.Output = strings.TrimSpace(pushBuf.String())
			} else {
				result.Output = err.Error()
			}
			result.RetryCount = attempt

			if attempt < pm.maxRetries {
				if pm.logger != nil {
					pm.logger.Warn(logging.CATEGORY_BUILD, fmt.Sprintf("Push failed, retrying in %v: %v", pm.retryDelay, err))
				}
				time.Sleep(pm.retryDelay)
				continue
			}

			if pm.logger != nil {
				pm.logger.Error(logging.CATEGORY_BUILD, fmt.Sprintf("Failed to push %s after %d attempts", task.ImageName, pm.maxRetries))
			}
			return result
		}

		// Success
		result.Status = "success"
		result.RetryCount = attempt

		if pm.logger != nil {
			pm.logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Successfully pushed %s (attempt %d)", task.ImageName, attempt))
		}
		return result
	}

	return result
}

// QueuePush adds a push task to the queue
func (pm *PushManager) QueuePush(imageName, servicePath string) chan PushResult {
	resultChan := make(chan PushResult, 1)

	pm.pushQueue <- PushTask{
		ImageName:   imageName,
		ServicePath: servicePath,
		ResultChan:  resultChan,
	}

	return resultChan
}

// GetPushStats returns statistics about the push manager
func (pm *PushManager) GetPushStats() map[string]interface{} {
	return map[string]interface{}{
		"max_concurrent": pm.maxConcurrent,
		"retry_delay":    pm.retryDelay.String(),
		"max_retries":    pm.maxRetries,
	}
}
