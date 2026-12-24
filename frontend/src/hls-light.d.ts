declare module 'hls.js/light' {
  type HlsErrorData = { fatal?: boolean; details?: string }
  class Hls {
    static isSupported(): boolean
    static Events: { ERROR: string }
    constructor(config?: {
      enableWorker?: boolean
      lowLatencyMode?: boolean
      maxBufferLength?: number
      maxMaxBufferLength?: number
      startPosition?: number
    })
    on(event: string, listener: (event: string, data: HlsErrorData) => void): void
    loadSource(url: string): void
    attachMedia(media: HTMLMediaElement): void
    destroy(): void
  }
  export default Hls
}
