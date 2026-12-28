declare module "claude-code" {
  interface PluginState {
    "tapit-cc": {
      nativeReviewIDs: { sid: string; id: string; project: string; tid: string; call: string; version: number } | null
    }
  }
}
