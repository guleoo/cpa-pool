<script setup lang="ts">
import { computed } from 'vue'
import type { Credential, CredentialQuota } from '../api/credentialsApi'
import { buildAccountSubscriptionPresentation } from '../model/accountSubscriptionPresentation'
import { useDetailI18n } from '../model/detailI18n'
import { formatDateTime } from '@/shared/utils/format'
const props = defineProps<{
  item: Credential
  quota?: CredentialQuota | null | undefined
  layout: 'card' | 'row'
}>()
const { d, t } = useDetailI18n()
const subscription = computed(() =>
  buildAccountSubscriptionPresentation({
    row: props.item,
    codexQuota: props.quota,
    t: d,
  }),
)
const daysClass = computed(() =>
  subscription.value.remainingDays === null
    ? ''
    : subscription.value.remainingDays <= 3
      ? 'accountPlanBadgeDaysDanger'
      : subscription.value.remainingDays <= 7
        ? 'accountPlanBadgeDaysWarning'
        : 'accountPlanBadgeDaysNormal',
)
const title = computed(() => {
  const value = subscription.value
  const lines = [value.planPresentation?.fullLabel]
  if (
    value.effectivePlanType &&
    value.effectivePlanType !== value.planPresentation?.fullLabel
  )
    lines.push(value.effectivePlanType)
  if (value.subscriptionUntilMs !== null) {
    const source =
      value.liveSubscriptionUntilMs !== null
        ? t('实时订阅到期', 'Live subscription expiry')
        : t('Token 订阅到期', 'Token subscription expiry')
    lines.push(
      `${source}: ${formatDateTime(new Date(value.subscriptionUntilMs).toISOString())}`,
    )
  }
  return lines.filter(Boolean).join('\n')
})
</script>
<template>
  <span
    v-if="
      subscription.planPresentation?.shortLabel &&
        subscription.planPresentation.shortLabel !== '-'
    "
    class="accountPlanBadge"
    :class="{ plain: layout === 'row' }"
    :title="title"
  >
    {{ subscription.planPresentation.shortLabel }}
    <span v-if="subscription.remainingDays !== null" class="accountPlanBadgeSep">·
      <span :class="daysClass">{{
        d('accounts.list_plan_remaining_days', {
          days: subscription.remainingDays,
          defaultValue: t(
            `${subscription.remainingDays} 天`,
            `${subscription.remainingDays} days`,
          ),
        })
      }}</span></span>
  </span>
  <span
    v-else-if="subscription.remainingDays !== null"
    class="accountPlanBadge"
    :class="daysClass"
    :title="title"
  >{{
    t(
      `${subscription.remainingDays} 天`,
      `${subscription.remainingDays} days`,
    )
  }}</span>
</template>
<style scoped src="./plus-subscription-badge.css"></style>
