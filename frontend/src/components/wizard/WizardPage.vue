<!--
This Source Code Form is subject to the terms of the Mozilla Public
License, v. 2.0. If a copy of the MPL was not distributed with this
file, You can obtain one at http://mozilla.org/MPL/2.0/.
-->
<script setup lang="ts">
import { useMutation, useQuery } from '@tanstack/vue-query'
import { useRouteQuery } from '@vueuse/router'
import { computed, onMounted, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { boardsQuery, createSchematicMutation, platformsQuery, schematicQuery } from '@/api/queries'
import AppSpinner from '@/components/AppSpinner.vue'
import ErrorNote from '@/components/ErrorNote.vue'
import StepArch from '@/components/wizard/StepArch.vue'
import StepBoard from '@/components/wizard/StepBoard.vue'
import StepCustomization from '@/components/wizard/StepCustomization.vue'
import StepExtensions from '@/components/wizard/StepExtensions.vue'
import StepFinal from '@/components/wizard/StepFinal.vue'
import StepPlatform from '@/components/wizard/StepPlatform.vue'
import StepTarget from '@/components/wizard/StepTarget.vue'
import StepVersion from '@/components/wizard/StepVersion.vue'
import WizardFooter from '@/components/WizardFooter.vue'
import { draft } from '@/wizard/draft'
import {
  clearFrom,
  currentStep,
  fromSchematic,
  parseQuery,
  previousStep,
  toQuery,
  toSchematic,
  type WizardParams,
} from '@/wizard/params'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

// The language was chosen from ?lang= when the app started, so drop it from the URL.
const lang = useRouteQuery('lang')

onMounted(() => (lang.value = undefined))

const query = computed(() => parseQuery(route.query))

// A schematic link (?schematic-id=) restores the choices that the schematic records.
const {
  data: schematic,
  isLoading: schematicLoading,
  error: schematicError,
} = useQuery(() => ({
  ...schematicQuery(query.value.schematicId ?? ''),
  enabled: !!query.value.schematicId,
}))
const restored = computed(() => (schematic.value ? fromSchematic(schematic.value) : undefined))

// The schematic records a board's overlay, not the board, so a restored board is found by its overlay; and the
// schematic of an SBC records its board's overlay.
const {
  data: boards,
  isLoading: boardsLoading,
  error: boardsError,
} = useQuery(() => ({
  ...boardsQuery(query.value.version ?? ''),
  enabled: !!query.value.version && (query.value.target === 'sbc' || !!restored.value?.overlay),
}))

watch(
  restored,
  (choices) => {
    if (choices) draft.value.embeddedConfig = choices.embeddedConfig
  },
  { immediate: true },
)

const params = computed<WizardParams>(() => {
  const q = query.value
  const choices = restored.value

  if (!choices) return q

  const overlay = choices.overlay
  const board =
    q.board ??
    boards.value?.find(
      (b) => b.overlay.name === overlay?.name && b.overlay.image === overlay?.image,
    )?.name

  return { ...q, ...choices.params, target: q.target ?? choices.params.target, board }
})

const restoring = computed(
  () => schematicLoading.value || (!!restored.value?.overlay && boardsLoading.value),
)
const restoreError = computed(() => (schematicError.value ?? boardsError.value)?.message)

const step = computed(() => currentStep(params.value))

// The footer is the same for every step, so it lives here: each step but the final one exposes whether it can go
// on, and goes on with its choices.
const stepComponent = useTemplateRef<{ canNext: boolean; next: () => void }>('step')

// The platform decides the architecture when it has only one, and Back skips the architecture step then.
const { data: platforms } = useQuery(() => ({
  ...platformsQuery(params.value.version ?? ''),
  enabled: params.value.target === 'cloud' && !!params.value.version,
}))

const archDecided = computed(() => {
  const p = params.value

  if (p.target === 'sbc') return true

  return (
    p.target === 'cloud' &&
    platforms.value?.find((pl) => pl.name === p.platform)?.architectures.length === 1
  )
})

function next(patch: Partial<WizardParams>) {
  Object.assign(draft.value, patch)

  const choices = { ...params.value, ...patch, schematicId: undefined }

  // Creating the schematic can take several seconds, so the last step waits on its Next button rather than on a blank
  // final step, and stays to show an error. An SBC's schematic needs its board's overlay: without the boards, the final
  // step creates it once they load.
  if (currentStep(choices) !== 'final' || (choices.target === 'sbc' && !boards.value)) {
    router.push({ query: toQuery(choices) })

    return
  }

  createSchematic(toSchematicOf(choices), {
    onSuccess: (result) => router.push({ query: toQuery({ ...choices, schematicId: result.id }) }),
  })
}

function back() {
  const previous = previousStep(step.value, params.value, archDecided.value)

  router.push({ query: previous ? toQuery(clearFrom(previous, params.value)) : {} })
}

// The final step has every choice, including those of a schematic link that the steps never saw, so going back
// from it starts each step from them.
watch(
  () => (step.value === 'final' && params.value.schematicId ? params.value : undefined),
  (choices) => {
    if (choices) Object.assign(draft.value, { ...choices, schematicId: undefined })
  },
  { immediate: true },
)

// A platform or board only applies to its own target, and so do overlay options, as in Omni's installation media
// wizard. The architecture needs no rule: the platform and board steps choose it, or leave it to its own step.
watch(
  () => draft.value.target,
  (target) => {
    if (target !== 'cloud') draft.value.platform = undefined

    if (target !== 'sbc') {
      draft.value.board = undefined
      draft.value.overlayOptions = undefined
    }
  },
)

// The customization step's Next creates the schematic of the choices, then goes on to the final step, which links to
// it. A final step reached without a schematic, such as from the browser history, creates it itself.
const {
  mutate: createSchematic,
  reset: resetCreate,
  isPending: createPending,
  error: createError,
} = useMutation(createSchematicMutation())
const creating = computed(
  () => step.value === 'final' && (createPending.value || boardsLoading.value),
)
const displayError = computed(
  () => restoreError.value ?? (step.value === 'final' ? createError.value?.message : undefined),
)

// An error from creating the schematic belongs to the step it was shown on.
watch(step, () => resetCreate())

function toSchematicOf(p: WizardParams) {
  const overlay =
    p.target === 'sbc' ? boards.value?.find((b) => b.name === p.board)?.overlay : undefined

  return toSchematic(p, draft.value.embeddedConfig ?? '', overlay)
}

watch(
  () => {
    const p = params.value

    if (step.value !== 'final' || p.schematicId) return undefined

    // An SBC's schematic needs its board's overlay.
    if (p.target === 'sbc' && !boards.value) return undefined

    return p
  },
  (p) => {
    if (!p) return

    createSchematic(toSchematicOf(p), {
      onSuccess: (result) => router.replace({ query: toQuery({ ...p, schematicId: result.id }) }),
    })
  },
  { immediate: true },
)
</script>

<template>
  <div class="flex h-full flex-col">
    <div class="relative grow overflow-auto">
      <main class="container mx-auto flex min-h-full flex-col px-base py-section">
        <AppSpinner v-if="restoring" class="size-8" />
        <p v-else-if="creating" class="flex items-center gap-snug type-body text-content-secondary">
          <AppSpinner class="size-8" />
          {{ t('final.creating') }}
        </p>
        <ErrorNote v-else-if="displayError" :message="displayError" />
        <!-- The step can't be changed while its schematic is being created. -->
        <div v-else class="contents" :inert="createPending">
          <ErrorNote v-if="createError" class="mb-base" :message="createError.message" />
          <StepTarget v-if="step === 'target'" ref="step" @next="next" />
          <StepVersion
            v-else-if="step === 'version'"
            ref="step"
            :target="params.target!"
            @next="next"
          />
          <StepPlatform
            v-else-if="step === 'platform'"
            ref="step"
            :version="params.version!"
            @next="next"
          />
          <StepBoard
            v-else-if="step === 'board'"
            ref="step"
            :version="params.version!"
            @next="next"
          />
          <StepArch
            v-else-if="step === 'arch'"
            ref="step"
            :target="params.target!"
            :version="params.version!"
            :platform="params.platform"
            @next="next"
          />
          <StepExtensions
            v-else-if="step === 'extensions'"
            ref="step"
            :version="params.version!"
            @next="next"
          />
          <StepCustomization
            v-else-if="step === 'customization'"
            ref="step"
            :target="params.target!"
            :version="params.version!"
            :board="params.board"
            :secure-boot="params.secureBoot"
            @next="next"
          />
          <StepFinal
            v-else-if="step === 'final' && params.schematicId"
            :schematic-id="params.schematicId"
            :target="params.target!"
            :version="params.version!"
            :arch="params.arch!"
            :platform="params.platform"
            :board="params.board"
            :secure-boot="params.secureBoot"
          />
        </div>
      </main>
    </div>

    <WizardFooter
      v-if="!restoring && !creating"
      :back="!!(restoreError || createError) || step !== 'target'"
      :next="step !== 'final' && !restoreError"
      :next-disabled="!stepComponent?.canNext"
      :busy="createPending"
      :busy-label="t('final.creating')"
      @back="back"
      @next="stepComponent?.next()"
    />
  </div>
</template>
