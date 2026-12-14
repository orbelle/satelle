package cli

const (
	kindNotChecked          = "not-checked"
	kindLocalFileNotIgnored = "local-file-not-ignored"
	kindLocalFileTracked    = "local-file-tracked"

	kindReposItemTargetUnregistered = "repos-item-target-unregistered"
	kindReposPartInvalidName        = "repos-part-invalid-name"
	kindReposPartSelf               = "repos-part-self"
	kindReposPartUnregistered       = "repos-part-unregistered"
	kindReposPartUnresolved         = "repos-part-unresolved"
	kindReposBranchPrefixUnsafe     = "repos-branch-prefix-unsafe"
	kindReposLocalStaleCopy         = "repos-local-stale-copy"
	kindReposCheckoutUnmapped       = "repos-checkout-unmapped"
	kindReposSubstrateTracked       = "repos-substrate-tracked"
	kindReposSubstrateLeftover      = "repos-substrate-leftover"
	kindReposExcludedPath           = "repos-excluded-path"
	kindReposCheckoutMissing        = "repos-checkout-missing"
	kindReposOriginUnreadable       = "repos-origin-unreadable"
	kindReposOriginMismatch         = "repos-origin-mismatch"
	kindReposCheckoutUnsafePath     = "repos-checkout-unsafe-path"
	kindReposOverMaxCount           = "repos-over-max-count"
	kindReposUnbound                = "repos-unbound"
	kindReposOnboardedTwice         = "repos-onboarded-twice"

	kindUpgradePre10 = "upgrade-pre-1-0"

	kindConfigMachineFileInvalid = "config-machine-file-invalid"
	kindConfigInvalid            = "config-invalid"

	kindUnknownKeysKey = "unknown-keys-key"

	kindAgentsBindingMissing         = "agents-binding-missing"
	kindAgentsBindingCommandPath     = "agents-binding-command-path"
	kindAgentsBindingDispatchEnv     = "agents-binding-dispatch-env"
	kindAgentsBindingNoAnswer        = "agents-binding-no-answer"
	kindAgentsBindingsMissingSummary = "agents-bindings-missing-summary"

	kindSubstrateUnreadable     = "substrate-unreadable"
	kindSubstrateMissingSurface = "substrate-missing-surface"

	kindVolatileUnreadable = "volatile-unreadable"
	kindVolatileLine       = "volatile-line"

	kindInitTemplateUnreadable = "init-template-unreadable"
	kindInitCategoryUnset      = "init-category-unset"
	kindInitFileMissing        = "init-file-missing"

	kindHarnessHookStale = "harness-hook-stale"
	kindHarnessUnwired   = "harness-unwired"
	kindHarnessNoneWired = "harness-none-wired"

	kindVersionsSettingsUnreadable           = "versions-settings-unreadable"
	kindVersionsDaemonNotInstalled           = "versions-daemon-not-installed"
	kindVersionsDaemonNotAnswering           = "versions-daemon-not-answering"
	kindVersionsSkew                         = "versions-skew"
	kindVersionsSupervisedDaemonNotAnswering = "versions-supervised-daemon-not-answering"
	kindVersionsSupervisedSkew               = "versions-supervised-skew"

	kindSyncSettingsUnreadable      = "sync-settings-unreadable"
	kindSyncStatusUnreadable        = "sync-status-unreadable"
	kindSyncNoPassRecorded          = "sync-no-pass-recorded"
	kindSyncStale                   = "sync-stale"
	kindSyncPassFailed              = "sync-pass-failed"
	kindSyncFork                    = "sync-fork"
	kindSyncTimerSettingsUnreadable = "sync-timer-settings-unreadable"
	kindSyncTimerNotInstalled       = "sync-timer-not-installed"
	kindSyncTimerInactive           = "sync-timer-inactive"

	kindSeatsUnreadable = "seats-unreadable"
	kindSeatsOrphaned   = "seats-orphaned"

	kindMovedUnreadable   = "moved-unreadable"
	kindMovedReselect     = "moved-reselect"
	kindMovedUnknownState = "moved-unknown-state"

	kindOpenItemsUnreadable = "open-items-unreadable"
	kindOpenItem            = "open-item"

	kindCheckSkillNotCheck      = "check-skill-not-check"
	kindCheckSkillCouldNotRun   = "check-skill-could-not-run"
	kindCheckSkillFinding       = "check-skill-finding"
	kindCheckSkillFailedSilent  = "check-skill-failed-silent"
	kindCheckSkillCouldNotCheck = "check-skill-could-not-check"

	kindContextOverLimit = "context-over-limit"

	kindSubstrateBudgetUnreadable     = "substrate-budget-unreadable"
	kindSubstrateBudgetOver           = "substrate-budget-over"
	kindSubstrateBudgetExceptionGrown = "substrate-budget-exception-grown"

	kindHerdrFileChanged = "herdr-file-changed"

	kindOriginPinConflict = "origin-pin-conflict"

	kindProjectsPathGone = "projects-path-gone"
)
