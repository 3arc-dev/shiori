package state

// RevertUnsentApprovalResponse restores a prepared response only when the
// execution owner has established that the transport was never invoked.
// An error may occur after publication and requires recovery, not a retry.
func (tx *Tx) RevertUnsentApprovalResponse(id, runID, requestID string, generation uint64) error {
	return tx.transitionApproval(id, runID, requestID, generation, "resolving", "judging", "")
}
