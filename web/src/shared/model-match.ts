const modelPattern = /^(\*?)([^*]+)(\*?)$/u

export function isModelPattern(value: string): boolean {
  const pattern = value.trim()
  return !pattern || modelPattern.test(pattern)
}

export function countMatchingModels(names: readonly string[], value: string): number | undefined {
  const pattern = value.trim()
  if (!pattern) return names.length
  const match = modelPattern.exec(pattern)
  if (!match) return undefined

  const [, leading, text, trailing] = match
  let matches: (name: string) => boolean
  if (leading && trailing) matches = (name) => name.includes(text)
  else if (leading) matches = (name) => name.endsWith(text)
  else if (trailing) matches = (name) => name.startsWith(text)
  else matches = (name) => name === text

  let count = 0
  for (const name of names) {
    if (matches(name)) count++
  }
  return count
}
