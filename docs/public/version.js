const CACHE_KEY = 'nanogate:latest-release-version';
const API_URL = 'https://api.github.com/repos/fiandev/nanogate/releases/latest';

async function fetchLatestVersion() {
  try {
    const cached = sessionStorage.getItem(CACHE_KEY);
    if (cached) return cached;
  } catch {}

  const res = await fetch(API_URL, {
    headers: {
      Accept: 'application/vnd.github+json',
      'X-GitHub-Api-Version': '2022-11-28',
    },
  });
  if (!res.ok) return null;

  const data = await res.json();
  const version = typeof data?.tag_name === 'string' ? data.tag_name.replace(/^v/, '') : null;
  if (!version) return null;

  try {
    sessionStorage.setItem(CACHE_KEY, version);
  } catch {}
  return version;
}

async function applyVersion() {
  const version = await fetchLatestVersion();
  if (!version) return;

  const footer = document.querySelector('.page-footer-copyright');
  if (footer && footer.textContent && !footer.textContent.includes(`v${version}`)) {
    footer.textContent = footer.textContent.replace('nanogate ~', `nanogate v${version} ~`);
  }
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', applyVersion);
} else {
  applyVersion();
}
document.addEventListener('astro:page-load', applyVersion);
