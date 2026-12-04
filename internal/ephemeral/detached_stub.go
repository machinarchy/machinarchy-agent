package ephemeral

import "github.com/machinarchy/machinarchy-agent/protocol/agentv1"

func selectSupervisor() string { return "" }

func (d *stateDir) detachedUnavailable(e *executor, request *agentv1.ExecRequest) *agentv1.ExecReply {
	return e.refusal(request.CommandID, agentv1.RefusalUnavailable, "detached runs are not available")
}

func (e *executor) status(dir *stateDir, r *agentv1.ExecRequest) *agentv1.ExecReply {
	return dir.detachedUnavailable(e, r)
}
func (e *executor) cancel(dir *stateDir, r *agentv1.ExecRequest) *agentv1.ExecReply {
	return dir.detachedUnavailable(e, r)
}
func (e *executor) cleanup(dir *stateDir, r *agentv1.ExecRequest) *agentv1.ExecReply {
	return dir.detachedUnavailable(e, r)
}
func (e *executor) launchDetached(dir *stateDir, r *agentv1.ExecRequest, _ []string) *agentv1.ExecReply {
	return dir.detachedUnavailable(e, r)
}
