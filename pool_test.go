package pond

import (
	"context"
	"errors"
	"math"
	"regexp"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alitto/pond/v2/internal/assert"
)

func TestPoolSubmit(t *testing.T) {

	pool := NewPool(100)

	var taskCount int = 1000
	var executedCount atomic.Int64

	for i := 0; i < taskCount; i++ {
		pool.Submit(func() {
			time.Sleep(1 * time.Millisecond)
			executedCount.Add(1)
		})
	}

	pool.Stop().Wait()

	assert.Equal(t, int64(taskCount), executedCount.Load())
}

func TestPoolSubmitAndWait(t *testing.T) {

	pool := NewPool(100)

	done := make(chan int, 1)
	task := pool.Submit(func() {
		done <- 10
	})

	err := task.Wait()

	assert.Equal(t, nil, err)
	assert.Equal(t, 10, <-done)
}

func TestPoolSubmitWithPanic(t *testing.T) {

	pool := NewPool(100)

	sampleErr := errors.New("sample error")

	task := pool.Submit(func() {
		panic(sampleErr)
	})

	err := task.Wait()

	// The returned error should be a wrapped error containing the panic error.
	assert.True(t, errors.Is(err, ErrPanic))
	assert.True(t, errors.Is(err, sampleErr))

	wrappedErrors := (err).(interface {
		Unwrap() []error
	}).Unwrap()

	assert.Equal(t, 2, len(wrappedErrors))
	assert.Equal(t, ErrPanic, wrappedErrors[0])
	assert.Equal(t, sampleErr, wrappedErrors[1])

	matches, err := regexp.MatchString(`task panicked: sample error, goroutine \d+ \[running\]:\n\s*runtime/debug\.Stack\(\)`, err.Error())
	assert.True(t, matches)
	assert.Equal(t, nil, err)
}

func TestPoolDefaultHasPanicRecoveryEnabled(t *testing.T) {
	p := NewPool(1)
	defer p.Stop().Wait()

	internalPool := p.(*pool)
	assert.True(t, internalPool.panicRecovery)
}

func TestPoolWithoutPanicRecoveryOption(t *testing.T) {
	p := NewPool(1, WithoutPanicRecovery())
	defer p.Stop().Wait()

	internalPool := p.(*pool)
	assert.Equal(t, false, internalPool.panicRecovery)
}

func TestPoolSubmitWithErr(t *testing.T) {

	pool := NewPool(100)

	task := pool.SubmitErr(func() error {
		return errors.New("sample error")
	})

	err := task.Wait()

	assert.Equal(t, "sample error", err.Error())
}

func TestPoolWithContextCanceled(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())

	pool := NewPool(10, WithContext(ctx))

	assert.Equal(t, int64(0), pool.RunningWorkers())
	assert.Equal(t, uint64(0), pool.SubmittedTasks())

	var taskCount int = 10000
	var executedCount atomic.Int64

	for i := 0; i < taskCount; i++ {
		pool.Submit(func() {
			time.Sleep(1 * time.Millisecond)
			executedCount.Add(1)
		})
	}

	assert.Equal(t, int64(10), pool.RunningWorkers())
	assert.Equal(t, uint64(taskCount), pool.SubmittedTasks())

	// Cancel the context after 5ms
	time.Sleep(5 * time.Millisecond)
	cancel()

	pool.Stop().Wait()

	assert.True(t, executedCount.Load() < int64(taskCount))
	assert.Equal(t, int64(0), pool.RunningWorkers())
}

func TestPoolStopAndWaitShouldNotDeadlockWhenContextCanceledWithQueuedTasks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool := NewPool(1, WithContext(ctx))

	firstTaskStarted := make(chan struct{})
	releaseFirstTask := make(chan struct{})

	firstTask := pool.Submit(func() {
		close(firstTaskStarted)
		<-releaseFirstTask
	})

	// This task stays queued while the only worker is blocked in the first task.
	secondTask := pool.Submit(func() {})

	<-firstTaskStarted
	cancel()
	close(releaseFirstTask)

	stopDone := make(chan struct{})
	go func() {
		pool.StopAndWait()
		close(stopDone)
	}()

	select {
	case <-stopDone:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("pool.StopAndWait blocked after context cancellation with queued tasks")
	}

	assert.Equal(t, context.Canceled, firstTask.Wait())
	assert.Equal(t, context.Canceled, secondTask.Wait())

	assert.Equal(t, uint64(2), pool.SubmittedTasks())
	assert.Equal(t, uint64(1), pool.CompletedTasks())
	assert.Equal(t, uint64(1), pool.SuccessfulTasks())
	assert.Equal(t, uint64(0), pool.FailedTasks())
	assert.Equal(t, uint64(1), pool.CanceledTasks())
	assert.Equal(t, uint64(0), pool.DroppedTasks())
	assert.Equal(t, uint64(0), pool.WaitingTasks())
	assert.Equal(t, int64(0), pool.RunningWorkers())
}

func TestPoolGoShouldNotRunQueuedTasksWhenContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool := NewPool(1, WithContext(ctx))

	firstTaskStarted := make(chan struct{})
	releaseFirstTask := make(chan struct{})

	err := pool.Go(func() {
		close(firstTaskStarted)
		<-releaseFirstTask
	})
	assert.Equal(t, nil, err)

	// This task stays queued while the only worker is blocked in the first task.
	var queuedTaskExecuted atomic.Bool
	err = pool.Go(func() {
		queuedTaskExecuted.Store(true)
	})
	assert.Equal(t, nil, err)

	<-firstTaskStarted
	cancel()
	close(releaseFirstTask)

	pool.StopAndWait()

	assert.Equal(t, false, queuedTaskExecuted.Load())

	assert.Equal(t, uint64(2), pool.SubmittedTasks())
	assert.Equal(t, uint64(1), pool.CompletedTasks())
	assert.Equal(t, uint64(1), pool.CanceledTasks())
	assert.Equal(t, uint64(0), pool.WaitingTasks())
	assert.Equal(t, int64(0), pool.RunningWorkers())
}

func TestPoolMetrics(t *testing.T) {

	pool := NewPool(100)

	// Assert counters
	assert.Equal(t, int64(0), pool.RunningWorkers())
	assert.Equal(t, uint64(0), pool.SubmittedTasks())
	assert.Equal(t, uint64(0), pool.CompletedTasks())
	assert.Equal(t, uint64(0), pool.FailedTasks())
	assert.Equal(t, uint64(0), pool.SuccessfulTasks())
	assert.Equal(t, uint64(0), pool.WaitingTasks())
	assert.Equal(t, uint64(0), pool.DroppedTasks())
	var taskCount int = 10000
	var executedCount atomic.Int64

	for i := 0; i < taskCount; i++ {
		n := i
		pool.SubmitErr(func() error {
			executedCount.Add(1)
			if n%2 == 0 {
				return nil
			}
			return errors.New("sample error")
		})
	}

	pool.Stop().Wait()

	assert.Equal(t, int64(taskCount), executedCount.Load())
	assert.Equal(t, int64(0), pool.RunningWorkers())
	assert.Equal(t, uint64(taskCount), pool.SubmittedTasks())
	assert.Equal(t, uint64(taskCount), pool.CompletedTasks())
	assert.Equal(t, uint64(taskCount/2), pool.FailedTasks())
	assert.Equal(t, uint64(taskCount/2), pool.SuccessfulTasks())
	assert.Equal(t, uint64(0), pool.DroppedTasks())
}

func TestPoolSubmitOnStoppedPool(t *testing.T) {

	pool := newPool(100, nil)

	pool.Submit(func() {})

	pool.StopAndWait()

	err := pool.Submit(func() {}).Wait()

	assert.Equal(t, ErrPoolStopped, err)

	err = pool.Go(func() {})

	assert.Equal(t, ErrPoolStopped, err)
	assert.Equal(t, true, pool.Stopped())
}

func TestNewPoolWithInvalidMaxConcurrency(t *testing.T) {
	assert.PanicsWithError(t, "maxConcurrency must be greater than or equal to 0", func() {
		NewPool(-1)
	})
}

func TestPoolStoppedAfterCancel(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())

	pool := NewPool(10, WithContext(ctx))

	err := pool.Submit(func() {
		cancel()
	}).Wait()

	// If the context is canceled during the task execution, the task should return the context error.
	assert.Equal(t, context.Canceled, err)

	err = pool.Submit(func() {}).Wait()

	// If the context is canceled, the pool should be stopped and the task should return the pool stopped error.
	assert.Equal(t, ErrPoolStopped, err)
	assert.True(t, pool.Stopped())

	err = pool.Go(func() {})

	assert.Equal(t, ErrPoolStopped, err)

	pool.StopAndWait()

	err = pool.Submit(func() {}).Wait()

	assert.Equal(t, ErrPoolStopped, err)

	err = pool.Go(func() {})

	assert.Equal(t, ErrPoolStopped, err)
}

func TestPoolWithQueueSize(t *testing.T) {

	pool := NewPool(1, WithQueueSize(10))

	assert.Equal(t, 10, pool.QueueSize())
	assert.Equal(t, false, pool.NonBlocking())

	var taskCount int = 50

	for i := 0; i < taskCount; i++ {
		pool.Submit(func() {
			time.Sleep(1 * time.Millisecond)
		})
	}

	pool.Stop().Wait()

	assert.Equal(t, uint64(taskCount), pool.SubmittedTasks())
	assert.Equal(t, uint64(taskCount), pool.CompletedTasks())
}

func TestPoolWithQueueSizeAndNonBlocking(t *testing.T) {

	pool := NewPool(10, WithQueueSize(10), WithNonBlocking(true))

	assert.Equal(t, 10, pool.QueueSize())
	assert.Equal(t, true, pool.NonBlocking())

	taskStarted := make(chan struct{}, 10)
	taskWait := make(chan struct{})

	for i := 0; i < 10; i++ {
		pool.Submit(func() {
			taskStarted <- struct{}{}
			<-taskWait
		})
	}

	// Wait for 10 tasks to start
	for i := 0; i < 10; i++ {
		<-taskStarted
	}

	assert.Equal(t, int64(10), pool.RunningWorkers())
	assert.Equal(t, uint64(10), pool.SubmittedTasks())
	assert.Equal(t, uint64(0), pool.WaitingTasks())

	// Saturate the queue
	for i := 0; i < 10; i++ {
		pool.Submit(func() {
			time.Sleep(10 * time.Millisecond)
		})
	}

	// Submit a task that should be dropped
	task := pool.Submit(func() {})

	// Unblock tasks
	close(taskWait)

	assert.Equal(t, ErrQueueFull, task.Wait())
	assert.Equal(t, uint64(1), pool.DroppedTasks())

	pool.Stop().Wait()
}

func TestPoolWithQueueSizeZero(t *testing.T) {

	pool := NewPool(1, WithQueueSize(0))

	assert.Equal(t, 0, pool.QueueSize())

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})

	firstTask := pool.Submit(func() {
		firstStarted <- struct{}{}
		<-releaseFirst
	})

	<-firstStarted

	secondTaskCh := make(chan Task, 1)
	secondRan := make(chan struct{}, 1)

	go func() {
		task := pool.Submit(func() {
			secondRan <- struct{}{}
		})
		secondTaskCh <- task
	}()

	time.Sleep(10 * time.Millisecond)

	assert.Equal(t, uint64(0), pool.WaitingTasks())

	select {
	case <-secondTaskCh:
		t.Fatalf("expected submit to block when queue size is zero and worker is busy")
	default:
	}

	droppedTask, ok := pool.TrySubmit(func() {})
	assert.True(t, !ok)
	assert.Equal(t, ErrQueueFull, droppedTask.Wait())
	assert.Equal(t, uint64(1), pool.DroppedTasks())

	close(releaseFirst)

	secondTask := <-secondTaskCh
	assert.Equal(t, nil, secondTask.Wait())

	select {
	case <-secondRan:
	case <-time.After(50 * time.Millisecond):
		t.Fatalf("second task was not executed after releasing the first")
	}

	assert.Equal(t, nil, firstTask.Wait())
	assert.Equal(t, uint64(0), pool.WaitingTasks())
	assert.Equal(t, uint64(3), pool.SubmittedTasks())
	assert.Equal(t, uint64(2), pool.CompletedTasks())
	assert.Equal(t, uint64(2), pool.SuccessfulTasks())
	assert.Equal(t, uint64(0), pool.FailedTasks())

	pool.Stop().Wait()
}

func TestPoolResize(t *testing.T) {

	pool := NewPool(1, WithQueueSize(10))

	assert.Equal(t, 1, pool.MaxConcurrency())

	waitForMetrics := func(waitingTasks uint64, runningWorkers int64) {
		t.Helper()

		deadline := time.Now().Add(2 * time.Second)
		for {
			currentWaitingTasks := pool.WaitingTasks()
			currentRunningWorkers := pool.RunningWorkers()
			if currentWaitingTasks == waitingTasks && currentRunningWorkers == runningWorkers {
				return
			}

			if time.Now().After(deadline) {
				t.Fatalf(
					"timed out waiting for metrics: expected waiting=%d running=%d, got waiting=%d running=%d",
					waitingTasks,
					runningWorkers,
					currentWaitingTasks,
					currentRunningWorkers,
				)
			}

			time.Sleep(1 * time.Millisecond)
		}
	}

	taskStarted := make(chan struct{}, 10)
	taskWait := make(chan struct{}, 10)

	// Submit 10 tasks
	for i := 0; i < 10; i++ {
		pool.Submit(func() {
			<-taskStarted
			<-taskWait
		})
	}

	// Unblock 3 tasks
	for i := 0; i < 3; i++ {
		taskStarted <- struct{}{}
	}

	// Verify only 1 task is running and 9 are waiting
	waitForMetrics(uint64(9), int64(1))

	// Increase max concurrency to 3
	pool.Resize(3)
	assert.Equal(t, 3, pool.MaxConcurrency())

	// Unblock 3 more tasks
	for i := 0; i < 3; i++ {
		taskStarted <- struct{}{}
	}

	// Verify 3 tasks are running and 7 are waiting
	waitForMetrics(uint64(7), int64(3))

	// Decrease max concurrency to 2
	pool.Resize(2)
	assert.Equal(t, 2, pool.MaxConcurrency())

	// Complete the 3 running tasks
	for i := 0; i < 3; i++ {
		taskWait <- struct{}{}
	}

	// Unblock all remaining tasks
	for i := 0; i < 4; i++ {
		taskStarted <- struct{}{}
	}

	// Ensure 2 tasks are running and 5 are waiting
	waitForMetrics(uint64(5), int64(2))

	close(taskWait)

	pool.Stop().Wait()
}

func TestPoolResizeBeforeWorkersRetire(t *testing.T) {
	for _, subpool := range []bool{false, true} {
		for _, test := range []struct {
			name          string
			retired       int
			maxWorkers    int
			running       int64
			startedQueued int
		}{
			{name: "still_above_limit", maxWorkers: 3, running: 5},
			{name: "partially_retired", retired: 2, maxWorkers: 4, running: 4, startedQueued: 1},
			{name: "grow_above_original_limit", maxWorkers: 7, running: 7, startedQueued: 2},
		} {
			name := test.name
			if subpool {
				name = "subpool/" + name
			}
			t.Run(name, func(t *testing.T) {
				var parent, pool Pool
				if subpool {
					parent = NewPool(10)
					pool = parent.NewSubpool(5)
				} else {
					pool = NewPool(5)
				}

				started := make(chan struct{}, 5)
				queuedStarted := make(chan struct{}, 2)
				releaseQueued := make(chan struct{})
				releases := make([]chan struct{}, 5)
				for i := range releases {
					releases[i] = make(chan struct{})
				}
				released := 0
				t.Cleanup(func() {
					for _, release := range releases[released:] {
						close(release)
					}
					close(releaseQueued)
					pool.StopAndWait()
					if parent != nil {
						parent.StopAndWait()
					}
				})

				for _, release := range releases {
					release := release
					pool.Submit(func() {
						started <- struct{}{}
						<-release
					})
				}
				for range releases {
					select {
					case <-started:
					case <-time.After(2 * time.Second):
						t.Fatal("timed out waiting for initial workers")
					}
				}
				for i := 0; i < 2; i++ {
					pool.Submit(func() {
						queuedStarted <- struct{}{}
						<-releaseQueued
					})
				}

				pool.Resize(1)
				for _, release := range releases[:test.retired] {
					close(release)
					released++
				}
				deadline := time.Now().Add(2 * time.Second)
				for pool.RunningWorkers() != int64(5-test.retired) {
					if time.Now().After(deadline) {
						t.Fatal("timed out waiting for workers to retire")
					}
					time.Sleep(time.Millisecond)
				}

				pool.Resize(test.maxWorkers)
				assert.Equal(t, test.maxWorkers, pool.MaxConcurrency())
				assert.Equal(t, test.running, pool.RunningWorkers())
				for i := 0; i < test.startedQueued; i++ {
					select {
					case <-queuedStarted:
					case <-time.After(2 * time.Second):
						t.Fatal("timed out waiting for queued tasks")
					}
				}
				assert.Equal(t, test.startedQueued, 2-int(pool.WaitingTasks()))
				if parent != nil {
					assert.Equal(t, uint64(5+2*test.startedQueued), parent.SubmittedTasks())
				}
			})
		}
	}
}

func TestSubpoolResizeBeforeWorkersRetireWithFullParent(t *testing.T) {
	parent := NewPool(5, WithQueueSize(0))
	pool := parent.NewSubpool(5, WithQueueSize(2))
	started := make(chan struct{}, 5)
	release := make(chan struct{})
	resized := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		<-resized
		pool.StopAndWait()
		parent.StopAndWait()
	})

	for i := 0; i < 5; i++ {
		pool.Submit(func() {
			started <- struct{}{}
			<-release
		})
	}
	for i := 0; i < 5; i++ {
		<-started
	}
	pool.Submit(func() {})
	pool.Submit(func() {})
	pool.Resize(1)
	go func() {
		pool.Resize(3)
		close(resized)
	}()

	select {
	case <-resized:
	case <-time.After(2 * time.Second):
		t.Fatal("resize blocked on the full parent while existing workers exceed the new limit")
	}
}

func TestPoolResizeWithZeroMaxConcurrency(t *testing.T) {
	pool := NewPool(10)

	pool.Resize(0)

	assert.Equal(t, math.MaxInt, pool.MaxConcurrency())
}

func TestPoolResizeWithNegativeMaxConcurrency(t *testing.T) {
	assert.PanicsWithError(t, "maxConcurrency must be greater than or equal to 0", func() {
		NewPool(10).Resize(-1)
	})
}

func TestPoolResizeWithQueueSizeZeroWakesBlockedSubmitters(t *testing.T) {
	for _, subpool := range []bool{false, true} {
		name := "pool"
		if subpool {
			name = "subpool"
		}
		t.Run(name, func(t *testing.T) {
			var parent, p Pool
			if subpool {
				parent = NewPool(4)
				p = parent.NewSubpool(1, WithQueueSize(0))
			} else {
				p = NewPool(1, WithQueueSize(0))
			}

			firstStarted := make(chan struct{})
			releaseFirst := make(chan struct{})
			extraStarted := make(chan struct{}, 3)
			releaseExtras := make(chan struct{})
			var releaseOnce sync.Once
			releaseAll := func() {
				releaseOnce.Do(func() {
					close(releaseFirst)
					close(releaseExtras)
				})
			}
			t.Cleanup(func() {
				releaseAll()
				p.StopAndWait()
				if parent != nil {
					parent.StopAndWait()
				}
			})

			firstTask := p.Submit(func() {
				close(firstStarted)
				<-releaseFirst
			})
			<-firstStarted

			submitted := make(chan Task, 3)
			for i := 0; i < 3; i++ {
				go func() {
					submitted <- p.Submit(func() {
						extraStarted <- struct{}{}
						<-releaseExtras
					})
				}()
			}

			// Wait until all 3 submitters have entered submit() and blocked waiting for a worker slot.
			internalPool := p.(*pool)
			deadline := time.Now().Add(2 * time.Second)
			for p.SubmittedTasks() < 4 || len(internalPool.submitWaiters) > 0 {
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for submitters to block")
				}
				runtime.Gosched()
			}
			time.Sleep(10 * time.Millisecond)

			select {
			case <-submitted:
				t.Fatal("expected submitters to block while the sole worker is busy")
			default:
			}

			// Grow max concurrency from 1 to 3: two blocked submitters must wake up immediately.
			p.Resize(3)
			assert.Equal(t, 3, p.MaxConcurrency())

			tasks := make([]Task, 0, 3)
			for i := 0; i < 2; i++ {
				select {
				case task := <-submitted:
					tasks = append(tasks, task)
				case <-time.After(time.Second):
					t.Fatalf("blocked submitter %d did not wake up after Resize(3)", i+1)
				}
				select {
				case <-extraStarted:
				case <-time.After(time.Second):
					t.Fatalf("task %d did not start after Resize(3)", i+1)
				}
			}

			assert.Equal(t, int64(3), p.RunningWorkers())

			// The 3rd blocked submitter must remain blocked while all 3 workers are busy.
			time.Sleep(10 * time.Millisecond)
			select {
			case <-submitted:
				t.Fatal("expected third submitter to remain blocked at max concurrency")
			default:
			}

			// Grow to unlimited concurrency: the remaining blocked submitter must wake up.
			p.Resize(0)
			select {
			case task := <-submitted:
				tasks = append(tasks, task)
			case <-time.After(time.Second):
				t.Fatal("remaining blocked submitter did not wake up after Resize(0)")
			}
			select {
			case <-extraStarted:
			case <-time.After(time.Second):
				t.Fatal("remaining task did not start after Resize(0)")
			}

			assert.Equal(t, int64(4), p.RunningWorkers())

			releaseAll()

			assert.Equal(t, nil, firstTask.Wait())
			for _, task := range tasks {
				assert.Equal(t, nil, task.Wait())
			}

			p.StopAndWait()

			assert.Equal(t, int64(0), p.RunningWorkers())
			assert.Equal(t, uint64(0), p.WaitingTasks())
			assert.Equal(t, uint64(4), p.SubmittedTasks())
			assert.Equal(t, uint64(4), p.CompletedTasks())
			assert.Equal(t, uint64(4), p.SuccessfulTasks())
			assert.Equal(t, uint64(0), p.FailedTasks())
		})
	}
}

func TestPoolResizeWithQueueSizeZeroRespectsActiveWorkers(t *testing.T) {
	p := NewPool(3, WithQueueSize(0))

	started := make(chan struct{}, 3)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() {
		releaseOnce.Do(func() {
			close(release)
		})
	}
	t.Cleanup(func() {
		releaseAll()
		p.StopAndWait()
	})

	for i := 0; i < 3; i++ {
		p.Submit(func() {
			started <- struct{}{}
			<-release
		})
	}
	for i := 0; i < 3; i++ {
		<-started
	}

	// Shrink below the active worker count; a new submission must block.
	p.Resize(1)

	goErrCh := make(chan error, 1)
	goStarted := make(chan struct{})
	go func() {
		goErrCh <- p.Go(func() {
			close(goStarted)
			<-release
		})
	}()

	internalPool := p.(*pool)
	deadline := time.Now().Add(2 * time.Second)
	for p.SubmittedTasks() < 4 || len(internalPool.submitWaiters) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Go submitter to block")
		}
		runtime.Gosched()
	}
	time.Sleep(10 * time.Millisecond)

	// Growing while active workers (3) still exceed the new limit (2) must keep the submitter blocked.
	p.Resize(2)
	time.Sleep(10 * time.Millisecond)
	select {
	case err := <-goErrCh:
		t.Fatalf("expected Go submitter to remain blocked while 3 workers exceed limit 2 (err=%v)", err)
	default:
	}

	// Growing above the active worker count (4 > 3) must wake the blocked submitter immediately.
	p.Resize(4)
	select {
	case err := <-goErrCh:
		assert.Equal(t, nil, err)
	case <-time.After(time.Second):
		t.Fatal("blocked Go submitter did not wake up after Resize(4)")
	}
	select {
	case <-goStarted:
	case <-time.After(time.Second):
		t.Fatal("Go task did not start after Resize(4)")
	}

	assert.Equal(t, int64(4), p.RunningWorkers())

	releaseAll()
	p.StopAndWait()

	assert.Equal(t, uint64(4), p.CompletedTasks())
	assert.Equal(t, uint64(4), p.SuccessfulTasks())
}

func TestPoolWithQueueSizeOne(t *testing.T) {

	pool := NewPool(1, WithQueueSize(1))

	task1 := make(chan struct{})
	task2 := make(chan struct{})
	taskCompleted := make(chan int, 10)

	// This task will start running immediately
	pool.Submit(func() {
		<-task1
		taskCompleted <- 1
	})

	// This task will fill up the queue
	pool.Submit(func() {
		<-task2
		taskCompleted <- 2
	})

	go func() {
		// This task will block because the queue is full
		pool.Submit(func() {
			taskCompleted <- 3
		})
	}()

	// Wait for the task 3 to block on submit
	time.Sleep(10 * time.Millisecond)

	go func() {
		// This task will block because the queue is full
		pool.Submit(func() {
			taskCompleted <- 4
		})
	}()

	// Wait for the task 4 to block on submit
	time.Sleep(10 * time.Millisecond)

	// Unblock first 2 tasks and attempt to submit another task right away
	task1 <- struct{}{}
	task2 <- struct{}{}

	// Wait for all tasks to run
	time.Sleep(10 * time.Millisecond)

	pool.StopAndWait()

	close(taskCompleted)

	results := make([]int, 0)

	for t := range taskCompleted {
		results = append(results, t)
	}

	assert.Equal(t, 4, len(results))
	assert.Equal(t, 1, results[0])
	assert.Equal(t, 2, results[1])
	assert.Equal(t, 7, results[2]+results[3])
}

func TestPoolSubmitWhileStopping(t *testing.T) {

	pool := NewPool(10)

	task := pool.Submit(func() {
		// Wait until the pool is stopped
		for !pool.Stopped() {
			time.Sleep(1 * time.Millisecond)
		}

		assert.Equal(t, true, pool.Stopped())

		// Submit a task to the pool while it is stopping
		err := pool.Submit(func() {}).Wait()

		assert.Equal(t, ErrPoolStopped, err)

		err = pool.Go(func() {})

		assert.Equal(t, ErrPoolStopped, err)

		err = pool.SubmitErr(func() error {
			return errors.New("sample error")
		}).Wait()

		assert.Equal(t, ErrPoolStopped, err)
	})

	stopErr := pool.Stop().Wait()

	assert.Equal(t, nil, task.Wait())

	assert.Equal(t, nil, stopErr)

	err := pool.Submit(func() {}).Wait()

	assert.Equal(t, ErrPoolStopped, err)

	err = pool.Go(func() {})

	assert.Equal(t, ErrPoolStopped, err)

	err = pool.SubmitErr(func() error {
		return errors.New("sample error")
	}).Wait()

	assert.Equal(t, ErrPoolStopped, err)

	pool.StopAndWait()
}

// Test that submitting tasks while the pool is stopping doesn't lead to a data race.
// Author: https://github.com/korotin
func TestPoolSubmitWhileStoppingHasNoRace(t *testing.T) {
	pool := NewPool(0)

	wg := sync.WaitGroup{}

	wg.Add(1)
	go func() {
		defer wg.Done()

		time.Sleep(500 * time.Microsecond)
		pool.StopAndWait()
	}()

	for i := 0; i < 10000; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			pool.Submit(func() {
				time.Sleep(10 * time.Millisecond)
			})
		}()
	}

	wg.Wait()
}

func TestPoolTrySubmit(t *testing.T) {
	pool := NewPool(1, WithQueueSize(1))

	completeFirstTask := make(chan struct{})

	// Test successful submission
	task, ok := pool.TrySubmit(func() {
		completeFirstTask <- struct{}{}
	})
	assert.True(t, ok)

	// Test submission to queue
	task2, ok := pool.TrySubmit(func() {})
	assert.True(t, ok)

	// Test failed submission when queue is full
	task3, ok := pool.TrySubmit(func() {})
	assert.True(t, !ok)

	<-completeFirstTask

	// Test submission to stopped pool
	pool.StopAndWait()
	task4, ok := pool.TrySubmit(func() {})
	assert.True(t, !ok)
	assert.Equal(t, ErrPoolStopped, task4.Wait())

	// Verify tasks completed successfully
	assert.Equal(t, nil, task.Wait())
	assert.Equal(t, nil, task2.Wait())
	assert.Equal(t, ErrQueueFull, task3.Wait())

	// Verify metrics
	assert.Equal(t, uint64(3), pool.SubmittedTasks())
	assert.Equal(t, uint64(2), pool.CompletedTasks())
	assert.Equal(t, uint64(2), pool.SuccessfulTasks())
	assert.Equal(t, uint64(0), pool.FailedTasks())
	assert.Equal(t, uint64(1), pool.DroppedTasks())
}

func TestPoolTrySubmitErr(t *testing.T) {
	pool := NewPool(1, WithQueueSize(1))

	completeFirstTask := make(chan struct{})

	// Test successful submission with no error
	task, ok := pool.TrySubmitErr(func() error {
		completeFirstTask <- struct{}{}
		return nil
	})
	assert.True(t, ok)

	// Test submission to queue with error
	task2, ok := pool.TrySubmitErr(func() error {
		return errors.New("sample error")
	})
	assert.True(t, ok)

	// Test failed submission when queue is full
	task3, ok := pool.TrySubmitErr(func() error {
		return nil
	})
	assert.True(t, !ok)

	<-completeFirstTask

	// Test submission to stopped pool
	pool.StopAndWait()
	task4, ok := pool.TrySubmitErr(func() error {
		return nil
	})
	assert.True(t, !ok)
	assert.Equal(t, ErrPoolStopped, task4.Wait())

	// Verify tasks completed successfully
	assert.Equal(t, nil, task.Wait())
	assert.Equal(t, "sample error", task2.Wait().Error())
	assert.Equal(t, ErrQueueFull, task3.Wait())

	// Verify metrics
	assert.Equal(t, uint64(3), pool.SubmittedTasks())
	assert.Equal(t, uint64(2), pool.CompletedTasks())
	assert.Equal(t, uint64(1), pool.SuccessfulTasks())
	assert.Equal(t, uint64(1), pool.FailedTasks())
	assert.Equal(t, uint64(1), pool.DroppedTasks())
}

// TestStopAndWaitWithGoexit reproduces issue #135: StopAndWait() blocks indefinitely
// when runtime.Goexit() is called inside a task. This commonly occurs with gomock
// in unit tests, which uses runtime.Goexit() when expectations fail.
func TestStopAndWaitWithGoexit(t *testing.T) {
	pool := NewPool(10)

	pool.SubmitErr(func() error {
		runtime.Goexit()
		return nil
	})

	done := make(chan struct{})
	go func() {
		pool.StopAndWait()
		close(done)
	}()

	select {
	case <-done:
		// StopAndWait completed - bug is fixed
	case <-time.After(2 * time.Second):
		t.Fatal("StopAndWait() blocked indefinitely")
	}
}

// TestTaskInvokesGoexitAndRecover
func TestTaskInvokesGoexitAndPoolRecovers(t *testing.T) {
	pool := NewPool(1)

	// Submit a task that will invoke runtime.Goexit() and kill the worker
	taskGoexit := pool.SubmitErr(func() error {
		runtime.Goexit()
		return nil
	})

	// Submit another task that should execute normally after the first task is killed
	taskNormal := pool.SubmitErr(func() error {
		return nil
	})

	done := make(chan struct{})
	go func() {
		pool.StopAndWait()
		close(done)
	}()

	select {
	case <-done:
		// StopAndWait completed
		assert.Equal(t, ErrPoolStopped, taskGoexit.Wait())
		assert.Equal(t, nil, taskNormal.Wait())

		assert.Equal(t, int64(0), pool.RunningWorkers())
		assert.Equal(t, uint64(2), pool.SubmittedTasks())
		assert.Equal(t, uint64(2), pool.CompletedTasks())
		assert.Equal(t, uint64(1), pool.SuccessfulTasks())
		assert.Equal(t, uint64(1), pool.FailedTasks())
		assert.Equal(t, uint64(0), pool.DroppedTasks())
	case <-time.After(2 * time.Second):
		t.Fatal("StopAndWait() blocked indefinitely")
	}
}

func TestPoolWaitingTasksUnderLoad(t *testing.T) {
	const queueSize = 64
	pool := NewPool(4, WithQueueSize(queueSize))
	defer pool.StopAndWait()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100000; i++ {
			pool.Go(func() {})
		}
	}()

	for {
		if waiting := pool.WaitingTasks(); waiting > queueSize {
			<-done
			t.Fatalf("waiting task count %d exceeds queue size %d", waiting, queueSize)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}
