// A changed test context invalidates old replies without retrying generation.
export function createRequestScope() {
  let version = 0
  return {
    begin() {
      version += 1
      return version
    },
    invalidate() {
      version += 1
    },
    isCurrent(requestVersion: number) {
      return requestVersion === version
    },
  }
}
