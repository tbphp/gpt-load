import { InvalidResponseError } from './http/errors'

export const credentialExample = '{"api_key":"sk-...","meta":{"account":"acct-A"}}'
export const credentialVariable = '${meta.account}'

// 与服务端相同，单个完整对象可以缩进，多条凭据按行读取。
export function credentialLines(raw: string): string[] {
  const value = raw.trim()
  if (value.startsWith('{') && value.includes('\n')) {
    try {
      JSON.parse(value)
      return [value]
    } catch {
      // 多行批量输入交给服务端逐条校验。
    }
  }
  return raw.split(/\r?\n/u).map((line) => line.trim())
}

export type RevealedCredential = Record<string, string | Record<string, string>>

export function readCredentialFields(raw: Record<string, unknown>): RevealedCredential {
  const fields: RevealedCredential = {}
  for (const [key, value] of Object.entries(raw)) {
    if (!/^[a-z][a-z0-9_]*$/u.test(key)) throw new InvalidResponseError()
    if (key === 'meta') {
      if (
        typeof raw.api_key !== 'string' ||
        !value ||
        typeof value !== 'object' ||
        Array.isArray(value)
      )
        throw new InvalidResponseError()
      fields.meta = Object.fromEntries(
        Object.entries(value).map(([name, item]) => {
          if (!/^[a-zA-Z0-9_-]+$/u.test(name) || typeof item !== 'string')
            throw new InvalidResponseError()
          return [name, item]
        }),
      )
    } else {
      if (typeof value !== 'string') throw new InvalidResponseError()
      fields[key] = value
    }
  }
  if (!Object.keys(fields).length) throw new InvalidResponseError()
  return fields
}

export function credentialText(fields: RevealedCredential, indent?: number): string {
  const values = Object.values(fields)
  return values.length === 1 && typeof values[0] === 'string'
    ? values[0]
    : JSON.stringify(fields, null, indent)
}
