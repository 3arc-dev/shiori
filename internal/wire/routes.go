package wire

import (
	"github.com/3arc-dev/shiori/internal/domain"
	file "github.com/3arc-dev/shiori/internal/gen/shiori/file/v1/filev1connect"
	history "github.com/3arc-dev/shiori/internal/gen/shiori/history/v1/historyv1connect"
	local "github.com/3arc-dev/shiori/internal/gen/shiori/local/v1/localv1connect"
	observation "github.com/3arc-dev/shiori/internal/gen/shiori/observation/v1/observationv1connect"
	pairing "github.com/3arc-dev/shiori/internal/gen/shiori/pairing/v1/pairingv1connect"
	session "github.com/3arc-dev/shiori/internal/gen/shiori/session/v1/sessionv1connect"
	worker "github.com/3arc-dev/shiori/internal/gen/shiori/worker/v1/workerv1connect"
)

// Listeners are inclusive masks. The daemon UI adds Daemon to UI.
// A read server adds Notifications only when a UI owner is available.
type Listener uint8

const (
	ReadSocket Listener = 1 << iota
	Notifications
	UI
	Daemon
	HTTPS
	Worker
)

type Scope = domain.RemoteScope

const (
	LocalOnly Scope = ""
	PairCode  Scope = "pair"
	ReadOnly        = domain.RemoteReadOnly
	Execute         = domain.RemoteExecute
	Full            = domain.RemoteFull
)

type Route struct {
	Procedure string
	Listeners Listener
	Minimum   Scope
}

// Routes maps application operations to generated procedure names. A listener
// must also have an implementation registered to make an operation available.
var Routes = map[string]Route{
	"updates.status":                    {observation.ObservationServiceGetUpdateStatusProcedure, HTTPS, ReadOnly},
	"updates.manage":                    {observation.ObservationServiceManageUpdateProcedure, HTTPS, Full},
	"events.watch":                      {observation.ObservationServiceWatchEventsProcedure, ReadSocket, LocalOnly},
	"app.status":                        {observation.ObservationServiceGetStatusProcedure, ReadSocket | UI | HTTPS, ReadOnly},
	"providers.diagnostics":             {observation.ObservationServiceGetProviderDiagnosticsProcedure, ReadSocket | UI | HTTPS, ReadOnly},
	"threads.list":                      {session.SessionServiceListThreadsProcedure, ReadSocket | UI | HTTPS, ReadOnly},
	"threads.get":                       {session.SessionServiceGetThreadProcedure, ReadSocket | UI, LocalOnly},
	"projects.list":                     {session.SessionServiceListProjectsProcedure, ReadSocket | UI | HTTPS, ReadOnly},
	"skills.list":                       {observation.ObservationServiceListSkillsProcedure, ReadSocket | UI, LocalOnly},
	"models.list":                       {observation.ObservationServiceListModelsProcedure, UI | HTTPS, ReadOnly},
	"quota.get":                         {observation.ObservationServiceGetQuotaProcedure, UI, LocalOnly},
	"ui.waitChanges":                    {observation.ObservationServiceWatchChangesProcedure, UI | HTTPS, ReadOnly},
	"ui.notify":                         {observation.ObservationServiceNotifyProcedure, Notifications, LocalOnly},
	"ui.notifySubagentQueue":            {observation.ObservationServiceNotifySubsessionQueueProcedure, Notifications, LocalOnly},
	"threads.createDraft":               {session.SessionServiceCreateDraftProcedure, UI | HTTPS, Execute},
	"threads.saveDraft":                 {session.SessionServiceSaveDraftProcedure, UI | HTTPS, Execute},
	"threads.send":                      {session.SessionServiceSendProcedure, UI | HTTPS, Execute},
	"threads.suggestNext":               {session.SessionServiceSuggestNextProcedure, UI | HTTPS, Execute},
	"threads.continue":                  {session.SessionServiceContinueThreadProcedure, HTTPS, Execute},
	"threads.enqueue":                   {session.SessionServiceEnqueueProcedure, UI | HTTPS, Execute},
	"threads.stop":                      {session.SessionServiceStopProcedure, UI | HTTPS, Execute},
	"threads.archive":                   {session.SessionServiceArchiveProcedure, UI | HTTPS, Execute},
	"threads.answerPermission":          {session.SessionServiceAnswerPermissionProcedure, UI | HTTPS, Full},
	"threads.fork":                      {session.SessionServiceForkProcedure, UI, LocalOnly},
	"threads.rewind":                    {session.SessionServiceRewindProcedure, UI | HTTPS, Full},
	"threads.undoRewind":                {session.SessionServiceUndoRewindProcedure, UI | HTTPS, Full},
	"threads.retryComputerUse":          {session.SessionServiceRetryComputerUseProcedure, UI, LocalOnly},
	"threads.resumeInterrupted":         {session.SessionServiceResumeInterruptedProcedure, UI, LocalOnly},
	"threads.dismissCrashRecovery":      {session.SessionServiceDismissCrashRecoveryProcedure, UI, LocalOnly},
	"threads.approvalRecovery":          {local.LocalManagementServiceGetApprovalRecoveryProcedure, UI, LocalOnly},
	"threads.resolveApprovalOutcome":    {local.LocalManagementServiceResolveApprovalOutcomeProcedure, UI, LocalOnly},
	"threads.dequeue":                   {session.SessionServiceDequeueProcedure, UI, LocalOnly},
	"threads.sendQueued":                {session.SessionServiceSendQueuedProcedure, UI, LocalOnly},
	"threads.steerQueued":               {session.SessionServiceSteerQueuedProcedure, UI, LocalOnly},
	"threads.handoff":                   {session.SessionServiceHandoffProcedure, UI, LocalOnly},
	"threads.setPermissionMode":         {session.SessionServiceSetPermissionModeProcedure, UI, LocalOnly},
	"threads.setTitle":                  {session.SessionServiceSetTitleProcedure, UI, LocalOnly},
	"threads.unarchive":                 {session.SessionServiceUnarchiveProcedure, UI, LocalOnly},
	"threads.delete":                    {session.SessionServiceDeleteProcedure, UI, LocalOnly},
	"projects.add":                      {local.LocalManagementServiceAddProjectProcedure, UI, LocalOnly},
	"projects.update":                   {local.LocalManagementServiceUpdateProjectProcedure, UI, LocalOnly},
	"projects.remove":                   {local.LocalManagementServiceRemoveProjectProcedure, UI, LocalOnly},
	"opencodeGo.key.get":                {local.LocalManagementServiceGetOpenCodeGoKeyProcedure, UI, LocalOnly},
	"opencodeGo.key.set":                {local.LocalManagementServiceSetOpenCodeGoKeyProcedure, UI, LocalOnly},
	"approvalSettings.get":              {local.LocalManagementServiceGetApprovalSettingsProcedure, UI, LocalOnly},
	"approvalSettings.set":              {local.LocalManagementServiceSetApprovalSettingsProcedure, UI, LocalOnly},
	"approvalSettings.addExactCommands": {local.LocalManagementServiceAddExactCommandsProcedure, UI, LocalOnly},
	"autoApproval.history":              {local.LocalManagementServiceGetApprovalHistoryProcedure, UI, LocalOnly},
	"autoApproval.matches":              {local.LocalManagementServiceMatchApprovalRulesProcedure, UI, LocalOnly},
	"autoApproval.test":                 {local.LocalManagementServiceTestAutoApprovalProcedure, UI, LocalOnly},
	"autoApproval.set":                  {local.LocalManagementServiceSetAutoApprovalProcedure, UI, LocalOnly},
	"autoApproval.organize":             {local.LocalManagementServiceOrganizeApprovalRulesProcedure, UI, LocalOnly},
	"judgeSettings.get":                 {local.LocalManagementServiceGetJudgeSettingsProcedure, UI, LocalOnly},
	"judgeSettings.set":                 {local.LocalManagementServiceSetJudgeSettingsProcedure, UI, LocalOnly},
	"judgeKey.set":                      {local.LocalManagementServiceSetJudgeKeyProcedure, UI, LocalOnly},
	"judgeKey.clear":                    {local.LocalManagementServiceClearJudgeKeyProcedure, UI, LocalOnly},
	"judgeStatus.get":                   {observation.ObservationServiceGetJudgeStatusProcedure, UI | HTTPS, ReadOnly},
	"defaultPermissionModes.get":        {local.LocalManagementServiceGetDefaultPermissionModesProcedure, UI, LocalOnly},
	"defaultPermissionModes.set":        {local.LocalManagementServiceSetDefaultPermissionModesProcedure, UI, LocalOnly},
	"remoteProjects.get":                {local.LocalManagementServiceGetRemoteProjectsProcedure, 0, LocalOnly},
	"remoteProjects.set":                {local.LocalManagementServiceSetRemoteProjectsProcedure, 0, LocalOnly},
	"mobileNotifications.get":           {local.LocalManagementServiceGetMobileNotificationsProcedure, Daemon, LocalOnly},
	"mobileNotifications.set":           {local.LocalManagementServiceSetMobileNotificationsProcedure, Daemon, LocalOnly},
	"remote.sharing":                    {local.LocalManagementServiceDeviceSharingProcedure, Daemon, LocalOnly},
	"remote.pair":                       {local.LocalManagementServicePairProcedure, Daemon, LocalOnly},
	"remote.enableAndPair":              {local.LocalManagementServiceEnableAndPairProcedure, Daemon, LocalOnly},
	"remote.devices":                    {local.LocalManagementServiceListDevicesProcedure, Daemon, LocalOnly},
	"remote.revoke":                     {local.LocalManagementServiceRevokeDeviceProcedure, Daemon, LocalOnly},
	"threads.getMobile":                 {session.SessionServiceGetMobileThreadProcedure, HTTPS, ReadOnly},
	"threads.getMobileTurns":            {session.SessionServiceGetMobileTurnsProcedure, HTTPS, ReadOnly},
	"threads.previewFile":               {file.FileServicePreviewFileProcedure, UI | HTTPS, Execute},
	"devices.unregister":                {pairing.PairingServiceUnregisterSelfProcedure, HTTPS, ReadOnly},
	"run.stop":                          {worker.WorkerServiceRunStopProcedure, Worker, LocalOnly},
	"run.steer":                         {worker.WorkerServiceRunSteerProcedure, Worker, LocalOnly},
	"permission.answer":                 {worker.WorkerServiceAnswerPermissionProcedure, Worker, LocalOnly},
	"hook.approve":                      {worker.WorkerServiceApproveHookProcedure, Worker, LocalOnly},
	"devices.pair":                      {pairing.PairingServiceRequestPairingProcedure, HTTPS, PairCode},
	"history.preferences":               {history.HistorySyncServiceGetPreferencesProcedure, HTTPS, ReadOnly},
	"history.manifest":                  {history.HistorySyncServiceListManifestProcedure, HTTPS, ReadOnly},
	"history.batch":                     {history.HistorySyncServiceGetBatchProcedure, HTTPS, ReadOnly},
	"executionProjects.get":             {local.LocalManagementServiceGetExecutionProjectsProcedure, Daemon, LocalOnly},
	"executionProjects.set":             {local.LocalManagementServiceSetExecutionProjectsProcedure, Daemon, LocalOnly},
	"remote.pending":                    {local.LocalManagementServiceListPendingPairingsProcedure, Daemon, LocalOnly},
	"remote.decide":                     {local.LocalManagementServiceDecidePairingProcedure, Daemon, LocalOnly},
	"remote.scope":                      {local.LocalManagementServiceSetDeviceScopeProcedure, Daemon, LocalOnly},
	"targets.prepareHandoff":            {local.LocalManagementServicePrepareHandoffProcedure, Daemon, LocalOnly},
	"targets.listHandoffs":              {local.LocalManagementServiceListHandoffsProcedure, Daemon, LocalOnly},
	"targets.handoff":                   {local.LocalManagementServiceTargetHandoffProcedure, Daemon, LocalOnly},
	"threads.inspectHandoffProject":     {session.SessionServiceInspectHandoffProjectProcedure, HTTPS, Execute},
	"remote.handoffWrites":              {local.LocalManagementServiceHandoffWritesProcedure, Daemon, LocalOnly},
	"threads.acceptHandoff":             {session.SessionServiceAcceptHandoffProcedure, HTTPS, Execute},
	"threads.getHandoffAcceptance":      {session.SessionServiceGetHandoffAcceptanceProcedure, HTTPS, Execute},
	"targets.list":                      {local.LocalManagementServiceListTargetsProcedure, Daemon, LocalOnly},
	"targets.pair":                      {local.LocalManagementServicePairTargetProcedure, Daemon, LocalOnly},
	"targets.remove":                    {local.LocalManagementServiceRemoveTargetProcedure, Daemon, LocalOnly},
	"targets.check":                     {local.LocalManagementServiceCheckTargetProcedure, Daemon, LocalOnly},
	"cli.run":                           {local.LocalManagementServiceRunCLIProcedure, Daemon, LocalOnly},
	"targets.run":                       {local.LocalManagementServiceRunOnTargetProcedure, Daemon, LocalOnly},
	"targets.live":                      {local.LocalManagementServiceGetLiveSessionProcedure, Daemon, LocalOnly},
	"targets.control":                   {local.LocalManagementServiceControlTargetSessionProcedure, Daemon, LocalOnly},
	"targets.session":                   {local.LocalManagementServiceGetTargetSessionProcedure, Daemon, LocalOnly},
	"targets.answer":                    {local.LocalManagementServiceAnswerTargetPermissionProcedure, Daemon, LocalOnly},
	"sync.status":                       {local.LocalManagementServiceListSyncStatusProcedure, Daemon, LocalOnly},
	"sync.set":                          {local.LocalManagementServiceSetHistorySyncProcedure, Daemon, LocalOnly},
	"sync.pull":                         {local.LocalManagementServicePullHistoryProcedure, Daemon, LocalOnly},
}
