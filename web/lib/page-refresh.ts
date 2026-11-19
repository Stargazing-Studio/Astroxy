export interface RefreshRequest {
  waitUntil: (result: Promise<boolean>) => void
}

export async function refreshPage() {
  const tasks: Promise<boolean>[] = []
  window.dispatchEvent(new CustomEvent<RefreshRequest>('app:refresh', {
    detail: { waitUntil: (result) => tasks.push(result) },
  }))
  const results = await Promise.allSettled(tasks)
  const succeeded = results.filter((result) => result.status === 'fulfilled' && result.value).length
  return { total: results.length, succeeded, failed: results.length - succeeded }
}
