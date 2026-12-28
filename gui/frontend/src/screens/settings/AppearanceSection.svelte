<script lang="ts">
  import { ThemeSwitch, theme } from '../../lib';
  import Row from './Row.svelte';
  import Section from './Section.svelte';
  const names = { system: 'Match this computer', light: 'Light', dark: 'Dark' } as const;
</script>

<Section title="Appearance">
  <Row label="Theme">
    <div class="line"><ThemeSwitch /><span>{names[theme.choice]}</span></div>
  </Row>
</Section>

<style>
  .line { display: flex; align-items: center; gap: var(--space-3); }
</style>
