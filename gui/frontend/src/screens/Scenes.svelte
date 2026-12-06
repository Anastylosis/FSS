<script lang="ts">
  import { EmptyState } from '../lib';

  /** The studio's URL, as stored by fss. */
  let { studio }: { studio: string } = $props();
</script>

<EmptyState title="Scenes" icon="folder">The scenes of {studio} will be listed here.</EmptyState>
