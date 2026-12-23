// Process the pasted provider redirect locally. Never navigate to the pasted
// URL or persist it in storage, history or a query parameter of the dashboard.
export function parseAuthorization(input: string, platform: string) {
  const value = input.trim()
  if (!value) return null
  let code = ''
  let state = ''
  if (/^https?:\/\//i.test(value)) {
    try {
      const params = new URL(value).searchParams
      code = params.get('code') || ''
      state = params.get('state') || ''
    } catch { return null }
  } else if (platform === 'anthropic') {
    const fragments = value.split('#')
    if (fragments.length > 2) return null
    code = fragments[0]
    state = fragments[1] || ''
  }
  return code && (platform === 'anthropic' || state) ? { code, state } : null
}
