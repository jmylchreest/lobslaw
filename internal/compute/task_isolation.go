package compute

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/internal/watch"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type skillAccessKey struct{}

type taskToolAccessKey struct{}

func (a *Agent) withTaskToolAccess(ctx context.Context, req ProcessMessageRequest) context.Context {
	return context.WithValue(ctx, taskToolAccessKey{}, func(name string) bool { return a.taskToolRestriction(ctx, req, name) == "" })
}

func taskToolAllowed(ctx context.Context, name string) bool {
	if check, ok := ctx.Value(taskToolAccessKey{}).(func(string) bool); ok {
		return check(name)
	}
	return true
}

const retiredConsoleCodeTool string = "console_code"

// SkillAccessAllowed is checked by skill_view after hook parameter rewriting.
func SkillAccessAllowed(ctx context.Context, name string) bool {
	if check, ok := ctx.Value(skillAccessKey{}).(func(string) bool); ok {
		return check(name)
	}
	return true
}

func (a *Agent) withSkillAccess(ctx context.Context, req ProcessMessageRequest) context.Context {
	return context.WithValue(ctx, skillAccessKey{}, func(name string) bool { return a.skillAllowed(ctx, req, name) })
}

func isolatedTask(ctx context.Context, req ProcessMessageRequest) bool {
	scope, ok := ctx.Value(taskExecutionKey{}).(*taskExecution)
	return req.BotID != "" && ok && !(scope.scope.CoordinatorConversation && req.Bot != nil && req.Bot.IsCoordinator)
}

func (a *Agent) pinnedForTask(ctx context.Context, req *ProcessMessageRequest) promptgen.PinnedBlocks {
	if a.cfg.PinnedProvider == nil || req.Bot.IsSpecialist() || isolatedTask(ctx, *req) || watch.Probing(ctx) {
		return promptgen.PinnedBlocks{}
	}
	return a.cfg.PinnedProvider(sessionKeyFor(req), userIDFor(req))
}

func taskMemoryTool(name string) bool {
	return strings.HasPrefix(name, "memory_") || strings.HasPrefix(name, "session_") || name == "dream_recap" || strings.HasPrefix(name, "pinned_")
}

// probeRefuses applies watch.ProbeAllows on the context, so a check steered by what it read still cannot speak.
func (a *Agent) probeRefuses(ctx context.Context, name string) bool {
	if !watch.Probing(ctx) {
		return false
	}
	var def *types.ToolDef
	// A skill dispatches ahead of the executor, so its name never borrows a builtin's definition.
	if a.cfg.Executor != nil && a.cfg.Executor.registry != nil && (a.cfg.Skills == nil || !a.cfg.Skills.Has(name)) {
		def, _ = a.cfg.Executor.registry.Get(name)
	}
	// The allow-list names builtins; an MCP or skill definition registered under one of those names is not it.
	if def != nil && !strings.HasPrefix(def.Path, BuiltinScheme) {
		def = nil
	}
	return !watch.ProbeAllows(name, def)
}

func (a *Agent) taskToolRestriction(ctx context.Context, req ProcessMessageRequest, name string) string {
	// Old continuations may still advertise this retired tool. Credentials must
	// never enter model context, including ordinary and coordinator turns.
	if name == retiredConsoleCodeTool {
		return "sign-in credentials are only available through authenticated human login"
	}
	if name == "task_create" && TaskIDFrom(ctx) != "" {
		return "already executing a task; carry out the assigned work instead of queuing it again"
	}
	if a.probeRefuses(ctx, name) {
		return "a watch check only reads and reports through " + watch.ReportTool + "; it cannot message anyone or schedule work"
	}
	if req.Bot != nil && len(req.Bot.FilterTools([]Tool{{Name: name}})) == 0 {
		return "tool is excluded by bot tool restrictions"
	}
	if isolatedTask(ctx, req) && taskMemoryTool(name) {
		return "task context is isolated from saved memory"
	}
	return ""
}

func (a *Agent) visibleTaskTools(ctx context.Context, req ProcessMessageRequest) []Tool {
	return slices.DeleteFunc(slices.Clone(req.Tools), func(t Tool) bool { return a.taskToolRestriction(ctx, req, t.Name) != "" })
}

func (a *Agent) visibleSkills(ctx context.Context, req ProcessMessageRequest, index []promptgen.SkillInfo) []promptgen.SkillInfo {
	return slices.DeleteFunc(slices.Clone(index), func(s promptgen.SkillInfo) bool { return !a.skillAllowed(ctx, req, s.Name) })
}

func (a *Agent) skillAllowed(ctx context.Context, req ProcessMessageRequest, name string) bool {
	if name == retiredConsoleCodeTool || a.probeRefuses(ctx, name) {
		return false
	}
	if req.Bot != nil && len(req.Bot.FilterTools([]Tool{{Name: name}})) == 0 {
		return false
	}
	if turn.CeilingRefusal(ctx, name, "") != "" {
		return false
	}
	return a.cfg.SkillAllowed == nil || a.cfg.SkillAllowed(ctx, name)
}

// SkillUnavailable is the refusal for a skill name the actor cannot read.
// A name that is not installed reads the same as one outside the allowed
// set, so the answer does not reveal which skills exist; both point the
// model back to its own index, which lists only names it may read, instead
// of leaving it to guess another name.
func SkillUnavailable(name string) string {
	return fmt.Sprintf("skill %q is not installed or is outside this actor's allowed set; use a name from the Installed Skills index", name)
}
