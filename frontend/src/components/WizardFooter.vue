<!--
This Source Code Form is subject to the terms of the Mozilla Public
License, v. 2.0. If a copy of the MPL was not distributed with this
file, You can obtain one at http://mozilla.org/MPL/2.0/.
-->
<script setup lang="ts">
import { refDebounced } from '@vueuse/core'
import { computed, toRef } from 'vue'
import { useI18n } from 'vue-i18n'

import AppIcon from '@/components/AppIcon.vue'
import AppSpinner from '@/components/AppSpinner.vue'

const props = defineProps<{
  /** Shows the Back button. */
  back?: boolean
  /** Shows the Next button. */
  next?: boolean
  /** Keeps Next in place but disabled, while the step has nothing to go on with yet. */
  nextDisabled?: boolean
  /** Disables the buttons while a step's request is in flight. */
  busy?: boolean
  /** Says what the request is doing, beside the buttons, once it has taken long enough to notice. */
  busyLabel?: string
}>()

const emit = defineEmits<{
  back: []
  next: []
}>()

const { t } = useI18n()

// A request that is over within 200ms shows nothing, so a quick one doesn't flash; the label goes as soon as it ends.
const busyDelayed = refDebounced(toRef(props, 'busy'), 200)
const showBusy = computed(() => props.busy && busyDelayed.value)
</script>

<template>
  <div
    class="flex flex-col items-center border-t border-border-default bg-surface-chrome px-base py-compact"
  >
    <!-- Back sits at the start and Next at the end, so neither moves when the other comes or goes. -->
    <div class="container flex items-center gap-snug">
      <button
        v-if="back"
        type="button"
        :disabled="busy"
        class="inline-flex items-center gap-tight rounded-sm border border-border-default bg-surface-card px-compact py-tight text-center type-control text-content-emphasis transition-colors hover:bg-surface-hover disabled:cursor-not-allowed disabled:opacity-50"
        @click="emit('back')"
      >
        <AppIcon name="arrow" class="size-3.5 rotate-180" />
        {{ t('button.back') }}
      </button>

      <div class="ms-auto flex items-center gap-snug">
        <p
          v-if="showBusy && busyLabel"
          class="inline-flex items-center gap-tight type-control text-content-secondary"
        >
          <AppSpinner class="size-4" />
          {{ busyLabel }}
        </p>

        <button
          v-if="next"
          type="button"
          :disabled="busy || nextDisabled"
          class="inline-flex items-center gap-tight rounded-sm border border-accent-fill bg-accent-fill px-compact py-tight text-center type-control text-content-on-accent transition-colors hover:bg-accent-fill-hover active:bg-accent-fill-active disabled:cursor-not-allowed disabled:opacity-50"
          @click="emit('next')"
        >
          {{ t('button.next') }}
          <AppIcon name="arrow" class="size-3.5" />
        </button>
      </div>
    </div>
  </div>
</template>
