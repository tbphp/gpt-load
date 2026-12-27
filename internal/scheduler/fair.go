package scheduler

import (
	"time"

	"gpt-load/internal/state"
)

// ChargeReplay 为已允许的显式同凭据重放取得名额，不放松普通重试的 tried 去重。
func (iterator *Iterator) ChargeReplay(selection Selection, ref state.CredentialRef) bool {
	if ref.ID != selection.CredentialID || ref.GroupID != selection.GroupID {
		return false
	}
	var charged bool
	consume := func(metas []state.CredentialMeta) {
		for _, meta := range metas {
			if meta.ID != ref.ID || meta.IdentityGeneration != ref.IdentityGeneration {
				continue
			}
			if selection.UpstreamModelID != nil && modelCooldownUntil(meta.ModelCooldowns, *selection.UpstreamModelID, iterator.operation, iterator.now()).After(iterator.now()) {
				continue
			}
			weight := effectiveWeight(selection.Group.WeightManual, meta.WeightManual)
			if weight > 0 {
				_, charged = iterator.selectCredential([]weightedCredential{{meta: meta, weight: weight}}, ref.ID, func(state.CredentialMeta) []string {
					if selection.UpstreamModelID == nil {
						return nil
					}
					return []string{*selection.UpstreamModelID}
				})
			}
		}
	}
	groups := []uint{ref.GroupID}
	if source, ok := iterator.credentials.(interface {
		WithCredentialCandidates([]uint, func(uint) bool, time.Time, func([]state.CredentialMeta))
	}); ok {
		source.WithCredentialCandidates(groups, nil, iterator.now(), consume)
	} else {
		consume(iterator.credentials.CollectCredentialCandidates(groups, nil, iterator.now()))
	}
	return charged
}

// selectCredential 只操作内存；真实 Registry 调用方同时持有凭据读锁。
// models 返回候选本次可服务的上游模型，仅对有待校准标记的成员调用。
func (iterator *Iterator) selectCredential(candidates []weightedCredential, preferred uint,
	models func(state.CredentialMeta) []string,
) (state.CredentialMeta, bool) {
	var selected state.CredentialMeta
	var found bool
	iterator.progress.WithLock(func(ledger *state.SchedulingLedger) {
		eligible := candidates[:0]
		baseline := ledger.Watermark
		hasBaseline := false
		for _, candidate := range candidates {
			member := ledger.Members[candidate.meta.ID]
			if member == nil || member.GroupID != candidate.meta.GroupID ||
				member.IdentityGeneration != candidate.meta.IdentityGeneration {
				continue
			}
			eligible = append(eligible, candidate)
			if !member.Pending && (!hasBaseline || member.Progress.Compare(baseline) > 0) {
				baseline, hasBaseline = member.Progress, true
			}
		}
		if len(eligible) == 0 || ledger.Sequence == ^uint64(0) {
			return
		}
		// 同批成员共用已有成员的领先进度，不能继承落后成员的历史欠额。
		// 入场对齐本组在轮转成员的最前进度，不受其他分组或本次缺席同组成员影响；
		// 整组都待入场时才沿用候选池基线。
		var frontiers map[uint]state.SchedulingProgress
		for _, candidate := range eligible {
			member := ledger.Members[candidate.meta.ID]
			// 旧请求可以继续记账，但不能用过期候选池完成新配置的入场校准。
			if (!ledger.GroupsKnown || ledger.Groups[member.GroupID]) &&
				iterator.snapshot != nil && iterator.snapshot.Revision >= ledger.GroupRevision &&
				(recoveredModel(member, candidate.meta, models, iterator.now()) || member.Pending) {
				if frontiers == nil {
					frontiers = groupFrontiers(ledger)
				}
				if frontier, ok := frontiers[member.GroupID]; ok {
					member.Admit(frontier)
				} else {
					member.Admit(baseline)
				}
			}
		}
		less := func(left, right weightedCredential) bool {
			a, b := ledger.Members[left.meta.ID], ledger.Members[right.meta.ID]
			if order := a.Progress.Compare(b.Progress); order != 0 {
				return order < 0
			}
			if a.LastSelected != b.LastSelected {
				return a.LastSelected < b.LastSelected
			}
			return a.ID < b.ID
		}
		first := eligible[0]
		for _, candidate := range eligible[1:] {
			if less(candidate, first) {
				first = candidate
			}
		}
		preferredFound := false
		for _, candidate := range eligible {
			if candidate.meta.ID == preferred {
				first, preferredFound = candidate, true
				break
			}
		}
		if !preferredFound && ledger.LastMember == first.meta.ID && len(eligible) > 1 && ledger.Consecutive >= 100 {
			var alternative weightedCredential
			for _, candidate := range eligible {
				if candidate.meta.ID != first.meta.ID && (alternative.meta.ID == 0 || less(candidate, alternative)) {
					alternative = candidate
				}
			}
			limit := uint64(99 + (first.weight+alternative.weight-1)/alternative.weight)
			if ledger.Consecutive >= limit {
				first = alternative
			}
		}
		member := ledger.Members[first.meta.ID]
		next, ok := member.Progress.Advance(uint64(first.weight))
		if !ok {
			return
		}
		member.Progress = next
		ledger.Sequence++
		member.LastSelected = ledger.Sequence
		ledger.Started = true
		if next.Compare(ledger.Watermark) > 0 {
			ledger.Watermark = next
		}
		if ledger.LastMember != member.ID {
			ledger.LastMember, ledger.Consecutive = member.ID, 1
		} else if ledger.Consecutive < 99+state.MaxWeight*state.MaxWeight {
			// 超过所有合法阈值后无需继续增长；亲和和单候选仍可持续分配。
			ledger.Consecutive++
		}
		selected, found = first.meta, true
	})
	return selected, found
}

// recoveredModel 清除已恢复模型的校准标记；仍在冷却的模型保留标记，等到真正恢复时再校准。
func recoveredModel(member *state.SchedulingMember, meta state.CredentialMeta,
	models func(state.CredentialMeta) []string, now time.Time,
) bool {
	if len(member.Realign) == 0 {
		return false
	}
	var recovered bool
	for _, model := range models(meta) {
		if _, marked := member.Realign[model]; marked && !meta.ModelCooldowns[model].After(now) {
			delete(member.Realign, model)
			recovered = true
		}
	}
	return recovered
}

// groupFrontiers 只在有成员入场时扫描账本，返回各分组在轮转成员的最前进度。
func groupFrontiers(ledger *state.SchedulingLedger) map[uint]state.SchedulingProgress {
	frontiers := make(map[uint]state.SchedulingProgress)
	for _, member := range ledger.Members {
		if member.Pending {
			continue
		}
		if current, ok := frontiers[member.GroupID]; !ok || member.Progress.Compare(current) > 0 {
			frontiers[member.GroupID] = member.Progress
		}
	}
	return frontiers
}
