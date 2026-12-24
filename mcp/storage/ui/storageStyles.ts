// The app is versioned independently of the dashboard’s compiled utilities.
// Keep the panel's layout and dialog geometry in its own release bundle.
export const storageStyles = `
  .storage-panel { position: relative; display: flex; height: 100%; min-height: 0; min-width: 0; }
  .storage-browser { display: flex; flex: 1; flex-direction: column; min-width: 0; min-height: 0; }
  .storage-scroll { container-type: inline-size; min-height: 0; flex: 1; overflow: auto; }
  .storage-table { width: 100%; table-layout: fixed; }
  .storage-table thead { position: sticky; top: 0; z-index: 1; background: var(--bg-card, Canvas); }
  .storage-size, .storage-visibility { width: 6rem; }
  .storage-actions { width: 5.75rem; }
  .storage-actions > div { display: flex; justify-content: flex-end; gap: .25rem; }
  .storage-date { width: 12rem; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .storage-icon-button { display: grid; place-items: center; width: 2rem; height: 2rem; border-radius: .25rem; }
  .storage-search { width: 12rem; }
  @media (max-width: 48rem) { .storage-search { flex: 1 1 100%; } .storage-new-folder { flex: 1 1 5rem; min-width: 0; } }
  @container (max-width: 43rem) { .storage-date { display: none; } }
  @container (max-width: 31rem) { .storage-visibility { display: none; } }
  @container (max-width: 23rem) { .storage-size { display: none; } }
  .storage-tile { display: grid; place-items: center; flex: none; width: 32px; height: 32px; overflow: hidden; }
  .storage-tile img { width: 32px; height: 32px; object-fit: contain; }
  .storage-details { flex: 0 0 min(36%, 24rem); }
  .storage-check-cell { width: 2rem; text-align: center; }
  .storage-check-cell input { appearance: auto; width: 1rem; height: 1rem; accent-color: var(--accent, AccentColor); }
  .storage-bulk-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: .5rem; }
  .storage-bulk-feedback details { max-height: 7rem; overflow: auto; }
  @media (max-width: 48rem) {
    .storage-details { position: absolute; inset: 0; z-index: 2; background: var(--bg-card, Canvas); }
  }
  .storage-transfers, .storage-bulk-dialog {
    position: fixed;
    inset: 0;
    margin: auto;
    width: min(42rem, calc(100% - 2rem));
    max-height: 90dvh;
    overflow: auto;
    background: var(--bg-card, Canvas);
    color: var(--text, CanvasText);
  }
  .storage-bulk-dialog { width: min(29rem, calc(100% - 2rem)); }
  .storage-transfers::backdrop, .storage-bulk-dialog::backdrop { background: rgb(0 0 0 / 0.6); }
  .storage-transfer-list { max-height: min(19rem, 38dvh); overflow: auto; }
  .storage-transfers progress { accent-color: var(--accent, AccentColor); }
  .storage-transfers button[aria-pressed="true"] { border-color: var(--accent, AccentColor); color: var(--accent, AccentColor); }
`;
