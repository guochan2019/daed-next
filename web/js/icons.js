// Only static, locally defined paths are inserted into page templates.
const paths = {
  traffic: "M2 12h5l3-8 4 16 3-8h5",
  engine: "M5 5h14v14H5z M9 9h6v6H9z M9 2v3m6-3v3M9 19v3m6-3v3M2 9h3m-3 6h3m14-6h3m-3 6h3",
  route: "M4 19l16-14m-6 0h6v6 M4 5l4 4m8 6 4 4m-6 0h6v-6",
  devices: "M12 16H3V4h16v4M8 16v4m-4 0h8m3-9h6v10h-6z",
  down: "M12 3v14m-6-6 6 6 6-6M4 21h16",
  up: "M12 17V3m-6 6 6-6 6 6M4 21h16",
  speed: "M3 18a10 10 0 1 1 18 0M12 14l5-5 M6 12h1M12 7V6M4 19h16",
  reload: "M20 11a8 8 0 1 0-2 6 M20 4v7h-7",
  plus: "M5 12h14 M12 5v14",
  info: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 11v5m0-9v.5",
};

export function icon(key) {
  return '<svg class="ui-icon" aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="' + paths[key] + '"/></svg>';
}
