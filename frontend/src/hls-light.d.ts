declare module 'hls.js/light' {
  type HlsErrorData = { fatal?: boolean; type?: string; details?: string; response?: { code?: number } }
  type HlsLevelLoadedData = {
    details?: {
      startSN?: number
      fragments?: Array<{ start?: number; programDateTime?: number | null }>
    }
  }
  class Hls {
    static isSupported(): boolean
    static Events: { ERROR: string; LEVEL_LOADED: string }
    constructor(config?: {
      enableWorker?: boolean
      lowLatencyMode?: boolean
      maxBufferLength?: number
      maxMaxBufferLength?: number
      startPosition?: number
      manifestLoadingMaxRetry?: number
      levelLoadingMaxRetry?: number
      fragLoadingMaxRetry?: number
    })
    on(event: string, listener: (event: string, data: HlsErrorData & HlsLevelLoadedData) => void): void
    loadSource(url: string): void
    attachMedia(media: HTMLMediaElement): void
    startLoad(startPosition?: number): void
    recoverMediaError(): void
    destroy(): void
  }
  export default Hls
}
