<script setup lang="ts">
import ConfigCenter from './ConfigCenter.vue'
</script>

<template>
  <div class="settings-view">
    <ConfigCenter />
  </div>
</template>

<style scoped>
.settings-view {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
</style>
