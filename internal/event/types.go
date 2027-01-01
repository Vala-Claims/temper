package event

const (
	RunCreated   = "run.created"
	RunStarted   = "run.started"
	RunCancelled = "run.cancelled"
	RunCompleted = "run.completed"
	RunFailed    = "run.failed"

	TaskClassified        = "task.classified"
	TaskAcceptanceDefined = "task.acceptance_defined"
	UserMessage           = "user.message"
	GoalShifted           = "goal.shifted"

	PlanCreated = "plan.created"
	PlanUpdated = "plan.updated"

	AgentSelected  = "agent.selected"
	AgentStarted   = "agent.started"
	AgentStopped   = "agent.stopped"
	AgentSwitched  = "agent.switched"
	SidecarBound   = "sidecar.bound"
	ModelCalled    = "model.called"
	ModelThinking  = "model.thinking"
	ModelCompleted = "model.completed"

	ToolRequested      = "tool.requested"
	ToolCompleted      = "tool.completed"
	FileModified       = "file.modified"
	WorkspaceDiff      = "workspace.diff"
	CheckpointCreated  = "checkpoint.created"
	CheckpointRestored = "checkpoint.restored"

	PromptQueued    = "prompt.queued"
	PromptDelivered = "prompt.delivered"
	PromptDraft     = "prompt.draft"

	TestExecuted        = "test.executed"
	CompileExecuted     = "compile.executed"
	EvaluationCompleted = "evaluation.completed"
	ProgressEvaluated   = "progress.evaluated"

	LoopDetected       = "loop.detected"
	StagnationDetected = "stagnation.detected"
	RegressionDetected = "regression.detected"
	StrategyChanged    = "strategy.changed"
	RoutingDecided     = "routing.decided"
	RecoveryStarted    = "recovery.started"
	RecoveryCompleted  = "recovery.completed"
	RecoveryOutcome    = "recovery.outcome"
	JudgeFailed        = "judge.failed"
	BudgetUnenforced   = "budget.unenforced"
	RecoveryFailed     = "recovery.failed"
	RecoveryDeferred   = "recovery.deferred"

	BranchPublished = "branch.published"
	PRCreated       = "pr.created"
	PRSynced        = "pr.synced"
	PRReady         = "pr.ready"
	PRClosed        = "pr.closed"
	PRMerged        = "pr.merged"
	ReviewCommented = "review.commented"
	ChecksReported  = "checks.reported"

	TaskArchived  = "task.archived"
	TaskRestored  = "task.restored"
	TaskDeleted   = "task.deleted"
	WorktreeClean = "worktree.cleaned"
)
