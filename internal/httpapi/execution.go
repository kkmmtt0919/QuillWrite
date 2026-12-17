package httpapi

import (
	"context"
	"time"

	"writing-workbench/internal/writing"
)

// An execution belongs to one assistant reply, even when a run is reused.
// Access to the executions map is protected by the handler's mutex.
type runExecution struct {
	ctx     context.Context
	cancel  context.CancelFunc
	replyID string
	stream  *messageStream
	prior   *writing.Run
	input   *writing.CreateRunInput
}

func newRunExecution(parent context.Context, replyID string, stream *messageStream, prior *writing.Run) *runExecution {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Minute)
	return &runExecution{ctx: ctx, cancel: cancel, replyID: replyID, stream: stream, prior: prior}
}
