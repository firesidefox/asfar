<template>
  <template v-for="(part, index) in parts" :key="index">
    <mark v-if="part.matched" class="ticket-keyword">{{ part.text }}</mark><template v-else>{{ part.text }}</template>
  </template>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { ticketHighlight } from './ticketHighlight'

const props = defineProps<{ text: string; query: string }>()
const parts = computed(() => ticketHighlight(props.text, props.query))
</script>

<style scoped>
.ticket-keyword {
  background: #ffe6a3;
  color: #593900;
  border-radius: 2px;
  padding: 0 1px;
  font-weight: 600;
}
</style>
