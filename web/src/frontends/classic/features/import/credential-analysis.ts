import { credentialLines } from '@shared/api-key-credential'
export interface CredentialAnalysis {
  raw: string
  nonEmptyCount: number
  emptyLineCount: number
  duplicateCount: number
  likelyAccessKeyCount: number
  tooManyCredentials: boolean
}

export function analyzeCredentials(raw: string): CredentialAnalysis {
  const lines = credentialLines(raw)
  const nonEmpty = lines.filter(Boolean)
  const seen = new Set<string>()
  let duplicateCount = 0

  for (const line of nonEmpty) {
    if (seen.has(line)) duplicateCount += 1
    else seen.add(line)
  }

  return {
    raw,
    nonEmptyCount: nonEmpty.length,
    emptyLineCount: raw ? lines.length - nonEmpty.length : 0,
    duplicateCount,
    likelyAccessKeyCount: nonEmpty.filter((line) => /^sk-gl-/i.test(line)).length,
    tooManyCredentials: nonEmpty.length > 5_000,
  }
}
