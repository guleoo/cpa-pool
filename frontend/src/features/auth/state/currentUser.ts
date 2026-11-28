import { readonly, ref } from 'vue'

import type { AuthUser } from '@/shared/types/api'

const currentUser = ref<AuthUser | null>(null)
const sessionCacheMs = 30_000
const sessionEventKey = 'cpa-helper-next-session-event'
let verifiedAt = 0
let generation = 0
let pending: { generation: number; promise: Promise<AuthUser> } | null = null

export function setCurrentUser(user: AuthUser | null): void {
  generation += 1
  currentUser.value = user
  verifiedAt = user ? Date.now() : 0
}

// Reuse a recently verified identity during navigation. Backend endpoints still
// authenticate and authorize every request independently.
export function ensureCurrentUser(load: () => Promise<AuthUser>): Promise<AuthUser> {
  if (currentUser.value && Date.now() - verifiedAt < sessionCacheMs) {
    return Promise.resolve(currentUser.value)
  }
  if (pending?.generation === generation) return pending.promise
  const started = generation
  const promise = load().then((user) => {
    // A logout, another login, or an HTTP 401 invalidates in-flight checks too.
    if (generation !== started) throw new Error('Session changed')
    setCurrentUser(user)
    return user
  }).catch((error: unknown) => {
    if (generation === started) setCurrentUser(null)
    throw error
  }).finally(() => {
    if (pending?.promise === promise) pending = null
  })
  pending = { generation: started, promise }
  return promise
}

export function notifySessionChanged(): void {
  setCurrentUser(null)
  try {
    localStorage.setItem(sessionEventKey, `${Date.now()}:${Math.random()}`)
  } catch {
    // Private browsing may disable storage; server authorization remains active.
  }
}

if (typeof window !== 'undefined') {
  window.addEventListener('storage', (event: StorageEvent) => {
    if (event.key === sessionEventKey) setCurrentUser(null)
  })
}

export function useCurrentUser() {
  return {
    currentUser: readonly(currentUser),
    setCurrentUser,
  }
}
