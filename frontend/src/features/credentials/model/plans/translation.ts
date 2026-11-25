// Helper uses its existing bilingual translator; no i18next runtime is required.
export type PlanTranslator = (
  key: string,
  options?: Record<string, unknown>,
) => string
