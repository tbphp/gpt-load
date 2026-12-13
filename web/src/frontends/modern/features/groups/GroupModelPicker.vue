<script setup lang="ts">
import { Check, ListChecks, Pencil, Plus, Search, Trash2, X } from '@lucide/vue'
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ModelCandidate } from '@modern/api/model-discovery'
import {
  AppButton,
  AppCollectionState,
  AppIconButton,
  AppListFrame,
  AppPagination,
  AppSwitch,
  AppTag,
  AppTextField,
} from '@modern/components/ui'
import { useURLState, positivePage } from '@modern/app/url-state'
import { useLoadingActivity, useLoadingFeedback } from '@modern/components/ui/loading'
import ModelSelectionDialog from '../models/ModelSelectionDialog.vue'
import ModelSourceBadges from '../models/ModelSourceBadges.vue'
import ModelPriceBadge from '../models/ModelPriceBadge.vue'
import {
  newModel,
  modelAliases,
  displayModelClients,
  removeModelAlias,
  renameModelAlias,
  sortModelsForDisplay,
  modelRoutes,
  modelErrors,
  type GroupDraftModel,
} from './group-create-rules'

const props = defineProps<{
  layout?: 'form' | 'list'
  candidates: readonly ModelCandidate[]
  connectionRevision: number
  discoverySupported: boolean
  canDiscover: boolean
  loading: boolean
  discoveryError?: string
  disabled?: boolean
  attempted?: boolean
  configuredPricing?: ReadonlyMap<string, Pick<ModelCandidate, 'pricingStatus' | 'pricingSource'>>
}>()
const models = defineModel<GroupDraftModel[]>({ required: true })
const emit = defineEmits<{ discover: []; cancelDiscovery: [] }>()
const { t, n } = useI18n()
const view = useURLState(
  ['models_q', 'models_page', 'models_size', 'pick_models'],
  (query) => ({
    q: typeof query.models_q === 'string' ? query.models_q : '',
    page: positivePage(query.models_page),
    size: [10, 20, 50].includes(Number(query.models_size)) ? Number(query.models_size) : 10,
    choosing: query.pick_models === '1',
  }),
  (value) => ({
    ...(value.q ? { models_q: value.q } : {}),
    ...(value.page > 1 ? { models_page: String(value.page) } : {}),
    ...(value.size !== 10 ? { models_size: String(value.size) } : {}),
    ...(value.choosing ? { pick_models: '1' } : {}),
  }),
)
const choosing = computed({
  get: () => view.value.choosing,
  set: (value) => {
    view.value.choosing = value
  },
})
const loaded = ref(false)
const search = computed({
  get: () => view.value.q,
  set: (value) => {
    view.value.q = value
    view.value.page = 1
  },
})
const page = computed({
  get: () => view.value.page,
  set: (value) => {
    view.value.page = value
  },
})
const pageSize = computed({
  get: () => view.value.size,
  set: (value) => {
    view.value.size = value
    view.value.page = 1
  },
})
const list = ref<InstanceType<typeof AppListFrame>>()
const fields = new Map<number, { focus(): void; $el?: HTMLElement }>()
const filtering = ref(false)
const feedback = useLoadingFeedback(filtering)
let trigger: HTMLElement | undefined
let nextKey = 1
// 固定每行进入表单时的排序锚点，避免编辑模型 ID 或新建空行时位置跳动失焦。
const sortAnchors = new Map<number, string>()
function syncSortAnchors(items: readonly GroupDraftModel[]): void {
  const active = new Set(items.map((item) => item.key))
  for (const key of sortAnchors.keys()) {
    if (!active.has(key)) sortAnchors.delete(key)
  }
  for (const item of items) {
    if (!sortAnchors.has(item.key)) sortAnchors.set(item.key, item.id.trim())
  }
}
watch(models, syncSortAnchors, { immediate: true, flush: 'sync' })
const routes = computed(() => modelRoutes(models.value))
const errors = computed(() => modelErrors(models.value))
const candidatesByID = computed(
  () => new Map(props.candidates.map((candidate) => [candidate.id, candidate])),
)
const orderedModels = computed(() => {
  void props.connectionRevision
  return sortModelsForDisplay(models.value, sortAnchors)
})
const filtered = computed(() => {
  const terms = search.value.trim().toLocaleLowerCase().split(/\s+/u).filter(Boolean)
  return orderedModels.value.filter((model) =>
    terms.every((term) =>
      [model.id, ...modelAliases(model)].join(' ').toLocaleLowerCase().includes(term),
    ),
  )
})
const rows = computed(() =>
  filtered.value
    .slice((page.value - 1) * pageSize.value, page.value * pageSize.value)
    .map((model) => ({ model, clients: displayModelClients(model) })),
)

watch([search, page, pageSize], async () => {
  filtering.value = true
  list.value?.scrollToTop()
  await nextTick()
  filtering.value = false
})
watch(
  () => filtered.value.length,
  (length) => {
    page.value = Math.min(page.value, Math.max(1, Math.ceil(length / pageSize.value)))
  },
)
watch(
  () => props.loading,
  (loading, previous) => {
    if (choosing.value && previous && !loading && !props.discoveryError) loaded.value = true
  },
)
watch(
  () => props.connectionRevision,
  () => {
    loaded.value = false
    choosing.value = false
    sortAnchors.clear()
    syncSortAnchors(models.value)
  },
)
watch(
  [choosing, () => props.canDiscover],
  ([open, allowed]) => {
    if (open && allowed && !loaded.value && !props.loading) emit('discover')
  },
  { immediate: true },
)
function fieldRef(key: number, element: unknown): void {
  if (element && typeof element === 'object' && 'focus' in element)
    fields.set(key, element as { focus(): void; $el?: HTMLElement })
  else fields.delete(key)
}
function reserveKeys(): void {
  for (const model of models.value) nextKey = Math.max(nextKey, model.key + 1)
}
async function focusModel(model: GroupDraftModel): Promise<void> {
  search.value = ''
  await nextTick()
  const index = orderedModels.value.findIndex((item) => item.key === model.key)
  if (index >= 0) page.value = Math.floor(index / pageSize.value) + 1
  await nextTick()
  const field = fields.get(model.key)
  field?.focus()
  field?.$el?.scrollIntoView({ block: 'nearest' })
}
async function addManual(): Promise<void> {
  if (props.disabled) return
  reserveKeys()
  const model = newModel('', nextKey++, 'manual')
  models.value = [...models.value, model]
  await focusModel(model)
}
function openSelection(event: MouseEvent): void {
  if (props.disabled || !props.canDiscover) return
  trigger = event.currentTarget as HTMLElement
  choosing.value = true
}
async function closeSelection(): Promise<void> {
  choosing.value = false
  emit('cancelDiscovery')
  await nextTick()
  if (trigger?.isConnected) trigger.focus({ preventScroll: true })
}
function addCandidates(candidates: ModelCandidate[]): void {
  if (props.disabled) return
  reserveKeys()
  models.value = [
    ...models.value,
    ...candidates
      .filter((candidate) => !routes.value.has(candidate.id))
      .map((candidate) => newModel(candidate.id, nextKey++, 'discovery')),
  ]
  void closeSelection()
}
function update(model: GroupDraftModel, changes: Partial<GroupDraftModel>): void {
  models.value = models.value.map((item) =>
    item.key === model.key ? { ...item, ...changes } : item,
  )
}
function addAlias(model: GroupDraftModel): void {
  if (!model.pendingAlias.trim() || props.disabled) return
  update(model, { aliases: modelAliases(model), pendingAlias: '' })
}
const editing = ref<{ model: GroupDraftModel; index: number; value: string }>()
const aliasFields = ref<InstanceType<typeof AppTextField>[]>([])
const renamedAliases = computed(() => {
  const edit = editing.value
  return edit ? renameModelAlias(edit.model, edit.index, edit.value) : undefined
})
async function editAlias(model: GroupDraftModel, index: number): Promise<void> {
  editing.value = { model, index, value: model.aliases[index] }
  await nextTick()
  aliasFields.value[0]?.focus()
  aliasFields.value[0]?.select()
}
function confirmAlias(): void {
  const edit = editing.value
  if (!edit || props.disabled || !renamedAliases.value) return
  if (models.value.includes(edit.model)) update(edit.model, { aliases: renamedAliases.value })
  editing.value = undefined
}
function leaveAlias(event: FocusEvent): void {
  if ((event.currentTarget as HTMLElement).contains(event.relatedTarget as Node | null)) return
  confirmAlias()
  editing.value = undefined
}
function removeAlias(model: GroupDraftModel, aliasIndex: number): void {
  update(model, { aliases: removeModelAlias(model, aliasIndex) })
}
defineExpose({
  editingAlias: computed(() => Boolean(editing.value)),
  focusFirstInvalid: async () => {
    const model = orderedModels.value.find((item) => errors.value.has(item.key))
    if (model) await focusModel(model)
  },
})
useLoadingActivity(() => filtering.value || props.loading)
</script>

<template>
  <section
    class="modern-create-models"
    :class="{ 'modern-create-models--list': layout === 'list' }"
    :aria-label="t('groupCreate.models')"
  >
    <div class="modern-create-model-heading">
      <AppTextField
        v-if="layout === 'list'"
        v-model="search"
        class="modern-create-model-search"
        :label="t('modelSelection.searchSelected')"
        label-hidden
        :placeholder="t('modelSelection.searchSelected')"
        :icon="Search"
        :loading="feedback"
        type="search"
        size="sm"
      />
      <h3 v-else>
        {{ t('groupCreate.models') }} <span>{{ n(models.length) }}</span>
      </h3>
      <div class="modern-create-model-tools">
        <AppButton
          v-if="discoverySupported"
          :icon="ListChecks"
          :variant="layout === 'list' ? 'outline' : 'brand'"
          size="sm"
          :disabled="disabled || !canDiscover"
          @click="openSelection"
          >{{ t('modelSelection.title') }}</AppButton
        >
        <slot name="actions" />
        <AppButton :icon="Plus" variant="ghost" size="sm" :disabled="disabled" @click="addManual">{{
          t('groupCreate.manualModel')
        }}</AppButton>
      </div>
    </div>
    <AppTextField
      v-if="layout !== 'list' && (models.length > 5 || search)"
      v-model="search"
      :label="t('modelSelection.searchSelected')"
      label-hidden
      :placeholder="t('modelSelection.searchSelected')"
      :icon="Search"
      :loading="feedback"
      type="search"
    />
    <AppListFrame
      ref="list"
      :label="t('groupCreate.models')"
      :flow="layout !== 'list'"
      :loading="filtering"
    >
      <template v-if="models.length" #header>
        <div class="modern-create-model-labels" aria-hidden="true">
          <span>{{ t('groupCreate.modelID') }}</span><span>{{ t('groupCreate.alias') }}</span>
        </div>
      </template>
      <AppCollectionState
        v-if="layout === 'list' && !rows.length"
        :title="t(models.length ? 'modelSelection.empty' : 'groupCreate.modelsOptional')"
      />
      <p v-else-if="!rows.length" class="modern-create-model-empty">
        {{ t(models.length ? 'modelSelection.empty' : 'groupCreate.modelsOptional') }}
      </p>
      <div v-else class="modern-create-model-rows">
        <div v-for="{ model, clients } in rows" :key="model.key" class="modern-create-model-row">
          <div class="modern-create-model-field">
            <AppTextField
              :ref="(element) => fieldRef(model.key, element)"
              :model-value="model.id"
              :label="t('groupCreate.modelID')"
              label-hidden
              :disabled="disabled"
              :error="
                attempted && errors.get(model.key) === 'id'
                  ? t('groupCreate.modelIDRequired')
                  : undefined
              "
              autocomplete="off"
              spellcheck="false"
              size="sm"
              @update:model-value="update(model, { id: $event, origin: 'manual' })"
            />
            <div v-if="clients.length || model.pendingAlias.trim()" class="modern-original-model">
              <AppSwitch
                size="sm"
                disable-hover
                :model-value="model.includeOriginal"
                :disabled="disabled"
                :label="t('groupCreate.enableOriginal') + ' · ' + model.id"
                @update:model-value="update(model, { includeOriginal: $event })"
              />
              {{ t('groupCreate.enableOriginal') }}
            </div>
          </div>
          <div class="modern-create-model-field">
            <div v-if="clients.length" class="modern-model-aliases">
              <div
                v-for="item in clients"
                :key="item.kind === 'original' ? 'original' : `alias-${item.aliasIndex}`"
                class="modern-model-alias-row"
              >
                <div
                  v-if="editing && editing.model === model && editing.index === item.aliasIndex"
                  class="modern-alias-editor"
                  @focusout="leaveAlias"
                  @keydown.esc.stop.prevent="editing = undefined"
                >
                  <AppTextField
                    ref="aliasFields"
                    v-model="editing.value"
                    :label="t('groupCreate.editAlias')"
                    label-hidden
                    size="sm"
                    autocomplete="off"
                    spellcheck="false"
                    :disabled="disabled"
                    :error="
                      editing.value.trim() && !renamedAliases
                        ? t('groupCreate.modelConflict')
                        : undefined
                    "
                    @keydown.enter.prevent="!$event.isComposing && confirmAlias()"
                  >
                    <template #suffix>
                      <AppIconButton
                        :icon="Check"
                        :label="t('ui.save')"
                        :tooltip="false"
                        :disabled="disabled || !renamedAliases"
                        size="xxs"
                        @pointerdown.prevent
                        @click="confirmAlias"
                      />
                      <AppIconButton
                        :icon="X"
                        :label="t('ui.cancel')"
                        :tooltip="false"
                        size="xxs"
                        @pointerdown.prevent
                        @click="editing = undefined"
                      />
                    </template>
                  </AppTextField>
                </div>
                <AppTag
                  v-else
                  :text="item.name"
                  :removable="item.kind === 'alias'"
                  disable-remove-hover
                  :tone="item.kind === 'original' ? 'neutral' : 'brand'"
                  mono
                  :disabled="disabled"
                  @remove="removeAlias(model, item.aliasIndex!)"
                >
                  <template v-if="item.kind === 'alias'" #actions>
                    <AppIconButton
                      class="modern-alias-edit"
                      :icon="Pencil"
                      size="xxs"
                      :label="t('groupCreate.editAlias') + ' · ' + item.name"
                      :tooltip="false"
                      :disabled="disabled"
                      @click.stop="editAlias(model, item.aliasIndex!)"
                    />
                  </template>
                </AppTag>
              </div>
            </div>
            <AppTextField
              :model-value="model.pendingAlias"
              :label="t('groupCreate.alias')"
              label-hidden
              :placeholder="t('groupCreate.addAlias')"
              :disabled="disabled"
              :error="
                attempted && errors.get(model.key) === 'duplicate'
                  ? t('groupCreate.modelConflict')
                  : undefined
              "
              autocomplete="off"
              spellcheck="false"
              size="sm"
              @update:model-value="update(model, { pendingAlias: $event })"
              @keydown.enter.prevent="!$event.isComposing && addAlias(model)"
            >
              <template #suffix>
                <AppIconButton
                  :icon="Plus"
                  size="xs"
                  :label="t('groupCreate.addAlias')"
                  :disabled="disabled || !model.pendingAlias.trim()"
                  @click="addAlias(model)"
                />
              </template>
            </AppTextField>
          </div>
          <AppIconButton
            :icon="Trash2"
            :label="t('groupCreate.removeModel', { name: model.id || t('groupCreate.modelID') })"
            size="sm"
            :disabled="disabled"
            @click="models = models.filter((item) => item.key !== model.key)"
          />
          <div class="modern-create-model-evidence">
            <ModelSourceBadges
              v-if="
                model.origin === 'manual' || candidatesByID.get(model.id.trim())?.sources?.length
              "
              :sources="candidatesByID.get(model.id.trim())?.sources"
              :manual="model.origin === 'manual'"
            />
            <ModelPriceBadge
              :candidate="
                candidatesByID.get(model.id.trim()) ?? configuredPricing?.get(model.id.trim())
              "
            />
          </div>
        </div>
      </div>
      <template v-if="layout === 'list' || models.length > 10" #footer>
        <AppPagination
          v-model:page="page"
          v-model:page-size="pageSize"
          mode="total"
          :total="filtered.length"
          :page-sizes="[10, 20, 50]"
          :disabled="disabled"
          :pending="feedback"
        />
      </template>
    </AppListFrame>
  </section>
  <ModelSelectionDialog
    v-if="choosing"
    :candidates="candidates"
    :current="routes"
    :loading="loading"
    :error="discoveryError"
    @close="closeSelection"
    @refresh="emit('discover')"
    @confirm="addCandidates"
  />
</template>

<style scoped>
.modern-create-models {
  display: grid;
  gap: var(--modern-space-3);
  min-width: 0;
}
.modern-create-models--list {
  display: flex;
  flex: 1;
  min-height: 0;
  flex-direction: column;
}
.modern-create-model-heading,
.modern-create-model-tools {
  display: flex;
  align-items: center;
  gap: var(--modern-space-2);
}
.modern-create-model-heading {
  flex-wrap: wrap;
  flex: none;
  padding-block: var(--modern-space-1);
}
.modern-create-model-heading h3 {
  font-size: var(--modern-font-size-body);
  font-weight: var(--modern-weight-semibold);
}
.modern-create-model-heading h3 span {
  color: var(--modern-muted);
  margin-left: var(--modern-space-1);
  font-weight: var(--modern-weight-regular);
}
.modern-create-model-search {
  flex: 1 1 180px;
  width: 180px;
  min-width: 160px;
  max-width: 280px;
}
.modern-create-model-tools {
  flex: 0 1 auto;
  margin-left: auto;
  justify-content: flex-end;
  flex-wrap: wrap;
}
.modern-create-models--list .modern-create-model-heading {
  display: grid;
  grid-template-columns: minmax(0, 1fr) max-content;
}
.modern-create-models--list .modern-create-model-search {
  width: 100%;
  min-width: 0;
  max-width: none;
}
.modern-create-models--list .modern-create-model-tools {
  flex-wrap: nowrap;
  margin-left: 0;
}
@container modern-workspace-panel (max-width: 460px) {
  .modern-create-models--list .modern-create-model-heading {
    grid-template-columns: minmax(0, 1fr);
  }
  .modern-create-models--list .modern-create-model-tools {
    flex-wrap: wrap;
  }
}
.modern-create-model-labels,
.modern-create-model-row {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr)) var(--modern-control-sm);
  gap: var(--modern-space-2);
  align-items: start;
}
.modern-create-model-labels {
  color: var(--modern-muted);
  font-size: var(--modern-font-size-small);
  padding: 0 var(--modern-space-1) var(--modern-space-2);
}
.modern-create-model-rows {
  display: grid;
  padding: var(--modern-space-1);
  gap: var(--modern-space-3);
}
.modern-create-model-evidence {
  grid-column: 1 / -1;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--modern-space-2);
}
.modern-create-model-empty {
  color: var(--modern-muted);
  font-size: var(--modern-font-size-secondary);
}
.modern-create-model-field {
  display: grid;
  min-width: 0;
  gap: var(--modern-space-1);
}
.modern-original-model {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--modern-space-1);
  font-size: var(--modern-font-size-small);
  color: var(--modern-muted);
}
.modern-model-aliases {
  display: grid;
  min-width: 0;
  gap: var(--modern-space-1);
}
.modern-model-alias-row {
  display: flex;
  align-items: center;
  min-width: 0;
  min-height: var(--modern-control-sm);
}
.modern-alias-editor {
  width: 100%;
  min-width: 0;
}
.modern-model-alias-row .modern-alias-edit,
.modern-model-alias-row .modern-alias-edit:hover:not(:active) {
  margin-inline-start: var(--modern-space-1);
  color: inherit;
  background: transparent;
}
.modern-create-models--list .modern-create-model-labels {
  border-bottom: var(--modern-line-width) solid var(--modern-border);
}
.modern-create-models--list .modern-create-model-rows {
  padding-block: 0 var(--modern-space-3);
  gap: 0;
}
.modern-create-models--list .modern-create-model-row {
  padding: var(--modern-space-3) 0;
  border-bottom: var(--modern-line-width) solid var(--modern-border);
  row-gap: var(--modern-space-1-5);
}
@media (max-width: 760px) {
  .modern-create-model-labels,
  .modern-create-model-row {
    grid-template-columns: repeat(2, minmax(0, 1fr)) var(--modern-touch-target);
    column-gap: var(--modern-space-1);
  }
  .modern-model-alias-row {
    min-height: var(--modern-touch-target);
  }
}
</style>
