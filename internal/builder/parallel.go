package builder

import (
	"fmt"
	"sync"
	"time"

	"github.com/addy-47/dockerz/internal/config"
	"github.com/addy-47/dockerz/internal/discovery"
	"github.com/addy-47/dockerz/internal/display"
	"github.com/addy-47/dockerz/internal/logging"
)

// ResourceAwareConfig holds configuration for resource-aware scheduling
type ResourceAwareConfig struct {
	EnableResourceMonitoring bool
	MaxCPUThreshold          float64
	MaxMemoryThreshold       float64
	MaxDiskThreshold         float64
	MonitorInterval          time.Duration
}

// BuildImages builds Docker images for discovered services in parallel.
// The optional display parameter is used for live status output in TTY mode.
func BuildImages(cfg *config.Config, discoveryResult *discovery.DiscoveryResult, maxProcesses int, disp ...*display.Display) ([]BuildResult, Summary) {
	startTime := time.Now()

	// Never start zero workers: 0 means "use the default" (see build.yaml docs).
	if maxProcesses <= 0 {
		maxProcesses = 4
	}

	// Get the status display if provided (TTY mode)
	var statusDisplay *display.Display
	if len(disp) > 0 {
		statusDisplay = disp[0]
	}

	// build.log is owned by the logger (see logging.NewLogger). Do not open a
	// second writer here: two append handles interleave lines without locking.
	if logger != nil {
		logger.Debug(logging.CATEGORY_BUILD, "=== Dockerz Build Log ===")
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Started at: %s", startTime.Format("2006-01-02 15:04:05")))
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Services to build: %d", len(discoveryResult.Services)))
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Max processes: %d", maxProcesses))
	}

	// Resource-aware scheduling configuration from config
	resourceConfig := ResourceAwareConfig{
		EnableResourceMonitoring: cfg.EnableResourceMonitoring,
		MaxCPUThreshold:          cfg.MaxCPUThreshold,
		MaxMemoryThreshold:       cfg.MaxMemoryThreshold,
		MaxDiskThreshold:         cfg.MaxDiskThreshold,
		MonitorInterval:          2 * time.Second,
	}

	// Initialize resource monitor
	var resourceMonitor *ResourceMonitor
	if resourceConfig.EnableResourceMonitoring {
		monitorConfig := ResourceMonitorConfig{
			MaxCPUThreshold:    resourceConfig.MaxCPUThreshold,
			MaxMemoryThreshold: resourceConfig.MaxMemoryThreshold,
			MaxDiskThreshold:   resourceConfig.MaxDiskThreshold,
			CheckInterval:      resourceConfig.MonitorInterval,
		}
		resourceMonitor = NewResourceMonitor(monitorConfig)
		resourceMonitor.Start()
		defer resourceMonitor.Stop()

		if logger != nil {
			logger.Info(logging.CATEGORY_PERFORMANCE, fmt.Sprintf("Resource-aware scheduling enabled: CPU<%.0f%%, Memory<%.0f%%, Disk<%.0f%%",
				resourceConfig.MaxCPUThreshold, resourceConfig.MaxMemoryThreshold, resourceConfig.MaxDiskThreshold))
			logger.Info(logging.CATEGORY_PERFORMANCE, fmt.Sprintf("System info: %s", GetSystemInfo()))
		}
	}

	// Initialize push manager if pushing is enabled
	var pushMgr *PushManager
	var mapMu sync.Mutex
	pushResultsMap := make(map[string]chan PushResult)
	if cfg.RegistryURL != "" && cfg.PushToRegistry {
		pushConcurrency := cfg.PushConcurrency
		if pushConcurrency == 0 {
			pushConcurrency = 2
		}
		pushMgr = NewPushManager(cfg, pushConcurrency)
		// A non-nil display means the live in-place ANSI display is active.
		// Push output must not be teed raw to the terminal in that mode.
		pushMgr.liveDisplay = statusDisplay != nil
		pushMgr.Start()
		if logger != nil {
			logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Parallel pushes enabled: max_concurrent=%d", pushConcurrency))
		}
	}

	// Prepare build tasks: wire ProgressCallback to the display (if active)
	// so that each Docker --progress=plain line updates the live status.
	// Service Path is the unique display ID; Name is display-only and may
	// collide across services (it may also differ from ImageName).
	tasks := make([]BuildTask, 0, len(discoveryResult.Services))
	for _, service := range discoveryResult.Services {
		svcID := service.Path // capture for closure; unique key for display matching
		task := BuildTask{
			ServicePath: service.Path,
			ServiceName: service.Name,
			ImageName:   service.ImageName,
			Tag:         service.Tag,
			Spec:        service.Spec,
			Config:      cfg,
			NeedsBuild:  service.NeedsBuild,
			Quiet:       statusDisplay != nil,
		}
		if statusDisplay != nil {
			task.ProgressCb = func(name, line string) {
				statusDisplay.Update(svcID, line)
			}
		}
		tasks = append(tasks, task)
	}

	if logger != nil {
		logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Starting parallel builds for %d services with max_processes=%d", len(tasks), maxProcesses))
	}
	// Channel to receive results
	resultsChan := make(chan BuildResult, len(tasks))

	// Semaphore to limit concurrent goroutines
	sem := make(chan struct{}, maxProcesses)

	// WaitGroup to wait for all goroutines to complete
	var wg sync.WaitGroup

	// Task queue for resource-aware scheduling
	taskQueue := make(chan BuildTask, len(tasks))
	for _, task := range tasks {
		taskQueue <- task
	}
	close(taskQueue)

	// Worker pool with resource-aware scheduling
	for i := 0; i < maxProcesses; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()

			for task := range taskQueue {
				// Resource-aware scheduling: wait for resources to be available
				if resourceMonitor != nil {
					for {
						if resourceMonitor.CanSchedule() {
							break
						}
						time.Sleep(500 * time.Millisecond)
					}
				}

				sem <- struct{}{} // Acquire semaphore

				// Report build start to status display (unique ID = ServicePath)
				if statusDisplay != nil {
					statusDisplay.ServiceStarted(task.ServicePath)
				}

				if !task.Quiet && logger != nil {
					logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Worker %d: Starting build for %s", workerID, task.ServicePath))
				}
				result := BuildDockerImage(task)

				// Release the build slot before QueuePush: QueuePush can block
				// when the push queue is full, and holding a slot while blocked
				// would stall other builds. Exactly one release per acquire:
				// this is the only release site, reached unconditionally on
				// every path after acquire above. Capacity currently equals the
				// worker count, so this adds no parallelism today; it keeps the
				// acquire/release pair correct if the two are ever decoupled.
				// TODO: requeue a blocked push task to get real concurrency.
				<-sem

				// Queue push if build was successful and push is requested
				if result.Status == "success" && result.PushStatus == "queued" && pushMgr != nil {
					if statusDisplay != nil {
						statusDisplay.ServicePushStarted(task.ServicePath)
					}
					// QueuePush outside mapMu so its blocking send cannot stall
					// other workers storing their results; lock only the store.
					pushChan := pushMgr.QueuePush(result.Image, task.ServicePath)
					mapMu.Lock()
					pushResultsMap[result.Service] = pushChan
					mapMu.Unlock()
				}

				resultsChan <- result
				if !task.Quiet && logger != nil {
					logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Worker %d: Completed build for %s (status: %s)", workerID, task.ServicePath, result.Status))
				}
			}
		}(i)
	}

	// Close results channel when all goroutines are done
	go func() {
		wg.Wait()
		close(resultsChan)
	}()

	// Collect results
	results := make([]BuildResult, 0, len(tasks))
	for result := range resultsChan {
		results = append(results, result)
		if logger != nil {
			msg := fmt.Sprintf("Service: %s, Image: %s, Status: %s", result.Service, result.Image, result.Status)
			if result.Status == "failed" {
				msg += fmt.Sprintf(", Build Output: %s", result.BuildOutput)
			}
			logger.Debug(logging.CATEGORY_BUILD, msg)
		}
	}

	// Wait for all pushes and update results.
	// Report each service's completion to the display as its push finishes
	// (per-push, not batch-after-all-pushes).
	if pushMgr != nil {
		if logger != nil {
			logger.Info(logging.CATEGORY_BUILD, "Waiting for all pushes to complete...")
		}
		pushMgr.Stop()

		for i, result := range results {
			if resChan, exists := pushResultsMap[result.Service]; exists {
				pushRes := <-resChan
				results[i].PushStatus = pushRes.Status
				results[i].PushOutput = pushRes.Output

				// Report per-push completion to display immediately
				if statusDisplay != nil {
					buildTime := result.EndTime.Sub(result.StartTime)
					if pushRes.Status == "success" {
						statusDisplay.ServiceDone(result.Service, result.Image, buildTime, 0)
					} else {
						errMsg := pushRes.Output
						if errMsg == "" {
							errMsg = "push failed"
						}
						statusDisplay.ServiceFailed(result.Service, errMsg)
					}
				}
			}
		}
	} else {
		// No push — report build completion per service
		if statusDisplay != nil {
			for _, result := range results {
				buildTime := result.EndTime.Sub(result.StartTime)
				switch result.Status {
				case "success":
					statusDisplay.ServiceDone(result.Service, result.Image, buildTime, 0)
				case "failed":
					errMsg := result.BuildOutput
					if errMsg == "" {
						errMsg = "build failed"
					}
					statusDisplay.ServiceFailed(result.Service, errMsg)
				default:
					// skipped — no report needed
				}
			}
		}
	}

	// Calculate summary
	totalDuration := time.Since(startTime)
	successfulBuilds := 0
	failedBuilds := 0
	failedPushes := 0

	for _, result := range results {
		if result.Status == "success" {
			successfulBuilds++
		} else {
			failedBuilds++
		}
		if result.PushStatus == "failed" {
			failedPushes++
		}
	}

	summary := Summary{
		TotalServices:    len(tasks),
		SuccessfulBuilds: successfulBuilds,
		FailedBuilds:     failedBuilds,
		FailedPushes:     failedPushes,
		Duration:         totalDuration,
	}

	// Write final summary to the log file through the logger.
	if logger != nil {
		logger.Debug(logging.CATEGORY_BUILD, "=== Build Summary ===")
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Total services: %d", summary.TotalServices))
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Successful builds: %d", summary.SuccessfulBuilds))
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Failed builds: %d", summary.FailedBuilds))
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Duration: %v", summary.Duration))
		logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("Completed at: %s", time.Now().Format("2006-01-02 15:04:05")))
		if summary.FailedBuilds > 0 {
			logger.Debug(logging.CATEGORY_BUILD, "Failed builds:")
			for _, result := range results {
				if result.Status == "failed" {
					logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("- %s: %s", result.Service, result.Image))
				}
			}
		}
		if summary.FailedPushes > 0 {
			logger.Debug(logging.CATEGORY_BUILD, "Failed pushes:")
			for _, result := range results {
				if result.PushStatus == "failed" {
					logger.Debug(logging.CATEGORY_BUILD, fmt.Sprintf("- %s: %s", result.Service, result.Image))
				}
			}
		}
	}

	return results, summary
}
