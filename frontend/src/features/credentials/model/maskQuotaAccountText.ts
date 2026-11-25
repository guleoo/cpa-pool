export function maskApiKey(key: string): string {
  const trimmed = String(key || '').trim()
  if (!trimmed) {
    return ''
  }

  const MASKED_LENGTH = 10
  const visibleChars = trimmed.length < 4 ? 1 : 2
  const start = trimmed.slice(0, visibleChars)
  const end = trimmed.slice(-visibleChars)
  const maskedLength = Math.max(MASKED_LENGTH - visibleChars * 2, 1)
  const masked = '*'.repeat(maskedLength)

  return `${start}${masked}${end}`
}

const API_KEY_MASK_REGEX =
  /(sk-proj-[A-Za-z0-9-_]{6,}|sk-ant-[A-Za-z0-9-_]{6,}|sk-[A-Za-z0-9-_]{6,}|sess-[A-Za-z0-9-_]{6,}|ghp_[A-Za-z0-9]{6,}|github_pat_[A-Za-z0-9_]{20,}|AIza[0-9A-Za-z-_]{8,}|hf_[A-Za-z0-9]{6,}|pk_[A-Za-z0-9]{6,}|rk_[A-Za-z0-9]{6,})/g
const AUTHORIZATION_MASK_REGEX =
  /\b(authorization\s*[:=]\s*)(?:bearer\s+)?[^\s,"'{}]+/gi
const BEARER_MASK_REGEX = /\bbearer\s+[A-Za-z0-9._~+/=-]{8,}/gi
const TOKEN_FIELD_MASK_REGEX =
  /\b(access_token|refresh_token|id_token)\b(\s*["']?\s*[:=]\s*["']?)[^"',\s&}]+/gi
const API_KEY_FIELD_MASK_REGEX =
  /\b(api[-_ ]?key|x-api-key)\b(\s*["']?\s*[:=]\s*["']?)[^"',\s&}]+/gi
const COOKIE_JSON_FIELD_MASK_REGEX =
  /("?(?:cookie|set-cookie)"?\s*:\s*")[^"]*(")/gi
const COOKIE_MASK_REGEX = /\b(cookie|set-cookie)\s*:\s*[^,\r\n"}]+/gi

/**
 * 将文本中的 API Key 片段替换为脱敏显示
 */
export function maskSensitiveText(value: string): string {
  const trimmed = String(value || '').trim()
  if (!trimmed) {
    return ''
  }

  return trimmed
    .replace(AUTHORIZATION_MASK_REGEX, '$1[redacted]')
    .replace(BEARER_MASK_REGEX, 'Bearer [redacted]')
    .replace(TOKEN_FIELD_MASK_REGEX, '$1$2[redacted]')
    .replace(API_KEY_FIELD_MASK_REGEX, '$1$2[redacted]')
    .replace(API_KEY_MASK_REGEX, (match) => maskApiKey(match))
    .replace(COOKIE_JSON_FIELD_MASK_REGEX, '$1[redacted]$2')
    .replace(COOKIE_MASK_REGEX, '$1: [redacted]')
}

const EMAIL_TOKEN_REGEX = /[^\s/\\()[\]{}<>:;"',]+@[^\s/\\()[\]{}<>:;"',]+/g

const maskEmailLike = (value: string) => {
  const trimmed = value.trim()
  const match = trimmed.match(/^([^@\s]{1,3})[^@\s]*@(.+)$/)
  if (!match) return trimmed
  return `${match[1]}***@${match[2]}`
}

const splitFileExtension = (value: string) => {
  const slashIndex = Math.max(value.lastIndexOf('/'), value.lastIndexOf('\\'))
  const dotIndex = value.lastIndexOf('.')

  if (dotIndex <= slashIndex + 1 || dotIndex >= value.length - 1) {
    return { base: value, suffix: '' }
  }

  return {
    base: value.slice(0, dotIndex),
    suffix: value.slice(dotIndex),
  }
}

export const maskQuotaAccountText = (value: string) => {
  const trimmed = String(value || '').trim()
  if (!trimmed || trimmed === '-') return trimmed

  const maskedSensitiveText = maskSensitiveText(trimmed)
  const maskedEmailText = maskedSensitiveText.replace(
    EMAIL_TOKEN_REGEX,
    (match) => maskEmailLike(match),
  )

  if (maskedEmailText !== trimmed) {
    return maskedEmailText
  }

  const { base, suffix } = splitFileExtension(maskedEmailText)
  if (base.length <= 8) {
    return maskedEmailText
  }

  return `${base.slice(0, 3)}***${base.slice(-4)}${suffix}`
}
