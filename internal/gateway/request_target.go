package gateway

import (
	"net/http"
	"strconv"

	"gpt-load/internal/state"
)

type requestTarget struct {
	groupID      uint
	credentialID uint
}

func takeRequestTarget(headers http.Header) (requestTarget, bool) {
	group, groupOK := takeTargetID(headers, "X-GPTLoad-Group-ID")
	credential, credentialOK := takeTargetID(headers, "X-GPTLoad-Credential-ID")
	return requestTarget{groupID: group, credentialID: credential}, groupOK && credentialOK
}

func takeTargetID(headers http.Header, name string) (uint, bool) {
	values := headers.Values(name)
	if len(values) == 0 {
		return 0, true
	}
	headers.Del(name)
	if len(values) != 1 {
		return 0, false
	}
	id, err := strconv.ParseUint(values[0], 10, strconv.IntSize)
	return uint(id), err == nil && id != 0
}

func (target requestTarget) matches(groupID, credentialID uint) bool {
	return (target.groupID == 0 || target.groupID == groupID) &&
		(target.credentialID == 0 || target.credentialID == credentialID)
}

// 只在调度器已授权的候选中取交集。空集合不能用 nil，后者表示不限制凭据。
func (target requestTarget) capture(registry runtimeCredentialRegistry, groups []uint) map[uint]state.CredentialRef {
	refs := registry.CaptureActiveCredentialRefs(groups)
	allowed := make(map[uint]state.CredentialRef, len(refs))
	for _, ref := range refs {
		if target.matches(ref.GroupID, ref.ID) {
			allowed[ref.ID] = ref
		}
	}
	return allowed
}

// 自动选模先按目标所在组筛选预设，最终调度仍需校验所选模型的访问范围。
func (target requestTarget) autoModelRefs(registry runtimeCredentialRegistry, key state.AccessKeyView) map[uint]state.CredentialRef {
	if target == (requestTarget{}) {
		return nil
	}
	groupID := target.groupID
	if groupID == 0 {
		ref, found := registry.CredentialRef(target.credentialID)
		if !found {
			return map[uint]state.CredentialRef{}
		}
		groupID = ref.GroupID
	}
	if _, allowed := key.Filters.Groups[groupID]; len(key.Filters.Groups) > 0 && !allowed {
		return map[uint]state.CredentialRef{}
	}
	return target.capture(registry, []uint{groupID})
}
