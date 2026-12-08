package future

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/alitto/pond/v2/internal/assert"
)

func TestCompositeFutureWait(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	resolve(0, "output1", nil)
	resolve(1, "output2", nil)
	resolve(2, "output3", nil)

	outputs, err := future.Wait(3)

	assert.Equal(t, nil, err)
	assert.Equal(t, 3, len(outputs))
	assert.Equal(t, "output1", outputs[0])
	assert.Equal(t, "output2", outputs[1])
	assert.Equal(t, "output3", outputs[2])
}

func TestCompositeFutureWaitWithError(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	sampleErr := errors.New("sample error")
	resolve(0, "output1", nil)
	resolve(1, "output2", nil)
	resolve(2, "output3", sampleErr)

	outputs, err := future.Wait(3)

	assert.Equal(t, sampleErr, err)
	assert.Equal(t, 3, len(outputs))
	assert.Equal(t, "output1", outputs[0])
	assert.Equal(t, "output2", outputs[1])
	assert.Equal(t, "", outputs[2])
}

func TestCompositeFutureWaitWithCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	future, resolve := NewCompositeFuture[string](ctx)

	cancel()

	resolve(0, "output1", nil)

	_, err := future.Wait(1)

	assert.Equal(t, context.Canceled, err)
}

func TestCompositeFutureResolveWithIndexOutOfRange(t *testing.T) {
	_, resolve := NewCompositeFuture[string](context.Background())

	assert.PanicsWithError(t, "index must be greater than or equal to 0", func() {
		resolve(-1, "output1", nil)
	})
}

func TestCompositeFutureWithMultipleWait(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	resolve(0, "output1", nil)

	outputs1, err := future.Wait(1)

	assert.Equal(t, nil, err)
	assert.Equal(t, 1, len(outputs1))
	assert.Equal(t, "output1", outputs1[0])

	resolve(1, "output2", nil)
	resolve(2, "output3", nil)

	outputs, err := future.Wait(3)

	assert.Equal(t, nil, err)
	assert.Equal(t, 3, len(outputs))
	assert.Equal(t, "output1", outputs[0])
	assert.Equal(t, "output2", outputs[1])
	assert.Equal(t, "output3", outputs[2])
}

func TestCompositeFutureWithErrorsAndMultipleWait(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	sampleErr := errors.New("sample error")
	resolve(0, "output1", sampleErr)

	outputs1, err := future.Wait(1)

	assert.Equal(t, sampleErr, err)
	assert.Equal(t, 1, len(outputs1))
	assert.Equal(t, "", outputs1[0])

	resolve(1, "output2", nil)
	resolve(2, "output3", nil)

	outputs, err := future.Wait(3)

	assert.Equal(t, sampleErr, err)
	assert.Equal(t, 3, len(outputs))
	assert.Equal(t, "", outputs[0])
	assert.Equal(t, "", outputs[1])
	assert.Equal(t, "", outputs[2])
}

func TestCompositeFutureWaitBeforeResoluion(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	go func() {
		time.Sleep(10 * time.Millisecond)
		resolve(0, "output1", nil)
	}()

	outputs, err := future.Wait(1)

	assert.Equal(t, nil, err)
	assert.Equal(t, 1, len(outputs))
	assert.Equal(t, "output1", outputs[0])
}

func TestCompositeFutureWaitBeforeContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	future, _ := NewCompositeFuture[string](ctx)

	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()

	outputs, err := future.Wait(1)

	assert.Equal(t, context.Canceled, err)
	assert.Equal(t, 1, len(outputs))
	assert.Equal(t, "", outputs[0])
}

func TestCompositeFutureWaitWithContextCanceledAfterResolution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	future, resolve := NewCompositeFuture[string](ctx)

	resolve(0, "output1", nil)
	cancel()

	outputs, err := future.Wait(1)

	assert.Equal(t, nil, err)
	assert.Equal(t, 1, len(outputs))
	assert.Equal(t, "output1", outputs[0])
}

func TestCompositeFutureWithMultipleDone(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	resolve(0, "output1", nil)

	outputs1, err := future.Wait(1)
	<-future.Done(1)

	assert.Equal(t, nil, err)
	assert.Equal(t, 1, len(outputs1))
	assert.Equal(t, "output1", outputs1[0])

	resolve(1, "output2", nil)
	resolve(2, "output3", nil)

	outputs, err := future.Wait(3)
	<-future.Done(3)

	assert.Equal(t, nil, err)
	assert.Equal(t, 3, len(outputs))
	assert.Equal(t, "output1", outputs[0])
	assert.Equal(t, "output2", outputs[1])
	assert.Equal(t, "output3", outputs[2])
}

func TestCompositeFutureWithErrorsAndMultipleDone(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	sampleErr := errors.New("sample error")
	resolve(0, "output1", sampleErr)

	outputs1, err := future.Wait(1)
	<-future.Done(1)

	assert.Equal(t, sampleErr, err)
	assert.Equal(t, 1, len(outputs1))
	assert.Equal(t, "", outputs1[0])

	resolve(1, "output2", nil)
	resolve(2, "output3", nil)

	outputs, err := future.Wait(3)
	<-future.Done(3)

	assert.Equal(t, sampleErr, err)
	assert.Equal(t, 3, len(outputs))
}

func TestCompositeFutureCancel(t *testing.T) {
	future, resolve := NewCompositeFuture[string](context.Background())

	resolve(0, "output1", nil)

	sampleErr := errors.New("sample error")
	future.Cancel(sampleErr)

	outputs, err := future.Wait(1)

	assert.Equal(t, nil, err)
	assert.Equal(t, 1, len(outputs))
}

func TestCompositeFutureDoneClosesOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	future, _ := NewCompositeFuture[string](ctx)

	done1 := future.Done(1)
	done2 := future.Done(2)

	cancel()

	for _, done := range []<-chan struct{}{done1, done2} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("Done did not close when the context was canceled")
		}
	}
}

func TestCompositeFutureDoneWatcherExitsOnResolution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Exercise pending Done() with a non-cancelable parent context as well.
	bgFuture, bgResolve := NewCompositeFuture[string](context.Background())
	bgDone := bgFuture.Done(1)
	bgResolve(0, "ok", nil)
	select {
	case <-bgDone:
	case <-time.After(time.Second):
		t.Fatal("Done did not close on resolution")
	}

	future, resolve := NewCompositeFuture[string](ctx)
	done1 := future.Done(1)
	done2 := future.Done(2)

	resolve(0, "a", nil)
	select {
	case <-done1:
	case <-time.After(time.Second):
		t.Fatal("done1 did not close after first resolution")
	}
	select {
	case <-done2:
		t.Fatal("done2 closed before second resolution")
	default:
	}

	resolve(1, "b", nil)
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("done2 did not close after second resolution")
	}

	// Registering another pending Done() after the watcher stopped must start a fresh watcher.
	done3 := future.Done(3)
	cancel()
	select {
	case <-done3:
	case <-time.After(time.Second):
		t.Fatal("done3 did not close when context was canceled after watcher restart")
	}

	cycleCtx, cycleCancel := context.WithCancel(context.Background())
	defer cycleCancel()

	// Warm up before taking baseline.
	warmFuture, warmResolve := NewCompositeFuture[string](cycleCtx)
	warmDone := warmFuture.Done(1)
	warmResolve(0, "ok", nil)
	<-warmDone

	before := runtime.NumGoroutine()
	for i := 0; i < 200; i++ {
		f, r := NewCompositeFuture[string](cycleCtx)
		d := f.Done(1)
		r(0, "ok", nil)
		<-d
	}

	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > before+10 && time.Now().Before(deadline) {
		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > before+10 {
		t.Fatalf("goroutine leak after resolved futures: before=%d after=%d", before, got)
	}
}
