package infra

import (
	"fmt"
	"log"
	"time"

	"github.com/KyloRilo/helios/pkg/secret"
)

// OpLogger provides structured logging with stable identifiers for operations and tasks.
// All log lines include the operation ID, cluster name, and revision for correlation.
type OpLogger struct {
	OperationID string
	ClusterName string
	Revision    string
	Redactor    *secret.Redactor
}

func (l *OpLogger) prefix() string {
	return fmt.Sprintf("op=%s cluster=%s rev=%s", l.OperationID, l.ClusterName, l.Revision)
}

func (l *OpLogger) redactor() *secret.Redactor {
	if l != nil && l.Redactor != nil {
		return l.Redactor
	}
	return secret.NewRedactor()
}

func (l *OpLogger) errorText(err error) string {
	if err == nil {
		return ""
	}
	return l.redactor().Redact(err.Error())
}

// OpStart logs the start of an operation.
func (l *OpLogger) OpStart(opType string) {
	log.Printf("[operation] %s type=%s status=started", l.prefix(), opType)
}

// OpEnd logs the completion of an operation.
func (l *OpLogger) OpEnd(opType, outcome string, duration time.Duration) {
	log.Printf("[operation] %s type=%s status=%s duration=%s", l.prefix(), opType, outcome, duration.Round(time.Millisecond))
}

// OpError logs an operation-level error.
func (l *OpLogger) OpError(opType string, err error) {
	log.Printf("[operation] %s type=%s error=%s", l.prefix(), opType, l.errorText(err))
}

// TaskStart logs the start of a task.
func (l *OpLogger) TaskStart(taskID, resource, action string) {
	log.Printf("[task] %s task=%s resource=%s action=%s status=started", l.prefix(), taskID, resource, action)
}

// TaskEnd logs the completion of a task.
func (l *OpLogger) TaskEnd(taskID, resource, action, outcome string, duration time.Duration) {
	log.Printf("[task] %s task=%s resource=%s action=%s status=%s duration=%s",
		l.prefix(), taskID, resource, action, outcome, duration.Round(time.Millisecond))
}

// TaskError logs a task-level error.
func (l *OpLogger) TaskError(taskID, resource, action string, err error) {
	log.Printf("[task] %s task=%s resource=%s action=%s error=%s", l.prefix(), taskID, resource, action, l.errorText(err))
}

// ReconcileStart logs the start of a reconciliation.
func (l *OpLogger) ReconcileStart() {
	log.Printf("[reconcile] cluster=%s rev=%s status=started", l.ClusterName, l.Revision)
}

// ReconcileEnd logs the completion of a reconciliation.
func (l *OpLogger) ReconcileEnd(convergence string, duration time.Duration, err error) {
	if err != nil {
		log.Printf("[reconcile] cluster=%s rev=%s status=failed convergence=%s duration=%s error=%s",
			l.ClusterName, l.Revision, convergence, duration.Round(time.Millisecond), l.errorText(err))
	} else {
		log.Printf("[reconcile] cluster=%s rev=%s status=complete convergence=%s duration=%s",
			l.ClusterName, l.Revision, convergence, duration.Round(time.Millisecond))
	}
}
