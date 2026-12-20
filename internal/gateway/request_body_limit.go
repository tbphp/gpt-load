package gateway

import (
	"gpt-load/internal/platform/config"
	"gpt-load/internal/platform/memlimit"
)

const (
	// maxRequestBodyBytes 是未指定 REQUEST_BODY_LIMIT_MIB 时的默认上限。
	maxRequestBodyBytes = int64(config.DefaultRequestBodyLimitMiB) << 20
	minRequestBodyBytes = int64(16 << 20)
	// requestBodyMemoryDivisor 把单个请求体限制在可用内存的 1/14：转发和协议转换期间请求体会以多份
	// 解码副本的形式占用自身大小数倍的内存，这一比例以按可用内存自动设置 GOMEMLIMIT 为前提。
	requestBodyMemoryDivisor = 14
)

// requestBodyLimitFor 保留内存自适应保护。显式上限可以低于 16 MiB，探测不到内存时直接使用上限。
func requestBodyLimitFor(memory memlimit.Memory, ceiling int64) int64 {
	if ceiling <= 0 {
		ceiling = maxRequestBodyBytes
	}
	available := memory.Available()
	if available <= 0 {
		return ceiling
	}
	return min(max(available/requestBodyMemoryDivisor, minRequestBodyBytes), ceiling)
}

// ConfigureRequestBodyLimit 在依赖装配阶段、HTTP 流量到达前按进程可用内存设置请求体上限。
func (handler *Handler) ConfigureRequestBodyLimit(memory memlimit.Memory, ceiling int64) {
	handler.requestBodyLimit = requestBodyLimitFor(memory, ceiling)
}

// RequestBodyLimit 返回生效的数据面请求体上限，传输大小和解码后大小都受它约束；未配置时为 128MiB。
func (handler *Handler) RequestBodyLimit() int64 {
	if handler.requestBodyLimit <= 0 {
		return maxRequestBodyBytes
	}
	return handler.requestBodyLimit
}
