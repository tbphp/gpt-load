// Codex 的 Responses 请求用 effort=disabled 表示 Persistent，区别于关闭思考的 mode=disabled。
export function logReasoningEffort(row: {
  channel_id: string | null
  operation: string | null
  reasoning: { effort: string | null } | null
}): string | null {
  const effort = row.reasoning?.effort ?? null
  if (row.channel_id === 'codex' && row.operation === 'responses_create' && effort === 'disabled')
    return 'Persistent'
  return effort
}
