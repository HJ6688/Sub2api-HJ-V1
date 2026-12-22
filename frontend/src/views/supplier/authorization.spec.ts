import { describe, expect, it } from 'vitest'
import { parseAuthorization } from './authorization'

describe('supplier provider callback', () => {
  it('extracts the authorization code and state only', () => {
    expect(parseAuthorization('http://localhost:1455/callback?state=xyz&code=a%2Bb&scope=test','openai'))
      .toEqual({ code: 'a+b', state: 'xyz' })
    expect(parseAuthorization('code#state','anthropic')).toEqual({code:'code',state:'state'})
    expect(parseAuthorization('short-code','anthropic')).toEqual({code:'short-code',state:''})
  })
  it('requires state for OpenAI and Gemini', () => {
    for (const p of ['openai','gemini']) {
      expect(parseAuthorization('short-code',p)).toBeNull()
      expect(parseAuthorization('https://localhost/?code=secret',p)).toBeNull()
      expect(parseAuthorization('javascript:alert(1)',p)).toBeNull()
    }
  })
})
