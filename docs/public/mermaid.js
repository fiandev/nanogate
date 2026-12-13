const LIGHT_THEME_VARS = {
  background: 'transparent',
  primaryColor: '#f1f5f9',
  primaryTextColor: '#0f172a',
  primaryBorderColor: '#334155',
  secondaryColor: '#f4f4f5',
  secondaryTextColor: '#18181b',
  secondaryBorderColor: '#52525b',
  tertiaryColor: '#faf5ff',
  tertiaryTextColor: '#581c87',
  tertiaryBorderColor: '#9333ea',
  lineColor: '#475569',
  textColor: '#0f172a',
  mainBkg: '#ffffff',
  nodeBorder: '#334155',
  clusterBkg: '#f8fafc',
  clusterBorder: '#cbd5e1',
  titleColor: '#0f172a',
  actorBkg: '#f1f5f9',
  actorBorder: '#334155',
  actorTextColor: '#0f172a',
  signalColor: '#475569',
  signalTextColor: '#0f172a',
  noteBkgColor: '#fffbebe6',
  noteBorderColor: '#b45309',
  noteTextColor: '#451a03',
  activationBkgColor: '#e2e8f0',
  activationBorderColor: '#1e293b',
  labelBoxBkgColor: '#f8fafc',
  labelBoxBorderColor: '#cbd5e1',
  labelTextColor: '#0f172a',
  loopTextColor: '#0f172a',
};

const DARK_THEME_VARS = {
  background: 'transparent',
  primaryColor: '#18181b',
  primaryTextColor: '#f4f4f5',
  primaryBorderColor: '#a1a1aa',
  secondaryColor: '#27272a',
  secondaryTextColor: '#f4f4f5',
  secondaryBorderColor: '#71717a',
  tertiaryColor: '#3b0764',
  tertiaryTextColor: '#f3e8ff',
  tertiaryBorderColor: '#c084fc',
  lineColor: '#94a3b8',
  textColor: '#f8fafc',
  mainBkg: '#09090b',
  nodeBorder: '#a1a1aa',
  clusterBkg: '#18181b',
  clusterBorder: '#3f3f46',
  titleColor: '#f8fafc',
  actorBkg: '#18181b',
  actorBorder: '#a1a1aa',
  actorTextColor: '#f4f4f5',
  signalColor: '#cbd5e1',
  signalTextColor: '#f8fafc',
  noteBkgColor: '#451a03',
  noteBorderColor: '#d97706',
  noteTextColor: '#fef3c7',
  activationBkgColor: '#27272a',
  activationBorderColor: '#d4d4d8',
  labelBoxBkgColor: '#18181b',
  labelBoxBorderColor: '#3f3f46',
  labelTextColor: '#f8fafc',
  loopTextColor: '#f8fafc',
};

const renderMermaid = async () => {
  const blocks = document.querySelectorAll('pre[data-language="mermaid"]');
  if (blocks.length === 0 && !document.querySelector('.mermaid[data-mermaid-src]')) return;

  const { default: mermaid } = await import(
    'https://cdn.jsdelivr.net/npm/mermaid@11/dist/mermaid.esm.min.mjs'
  );

  blocks.forEach((pre) => {
    const lines = pre.querySelectorAll('.ec-line');
    const src =
      lines.length > 0
        ? Array.from(lines, (el) => el.textContent).join('\n')
        : pre.textContent || '';
    const container = document.createElement('div');
    container.className = 'mermaid not-content';
    container.style.overflowX = 'auto';
    container.style.textAlign = 'center';
    container.style.margin = '1.5rem 0';
    container.dataset.mermaidSrc = src;
    container.textContent = src;
    const wrapper = pre.closest('.expressive-code');
    if (wrapper) {
      wrapper.after(container);
      (pre.closest('figure') || pre).remove();
    } else {
      pre.replaceWith(container);
    }
  });

  const draw = async () => {
    const diagrams = document.querySelectorAll('.mermaid[data-mermaid-src]');
    if (diagrams.length === 0) return;
    const isLight = document.documentElement.dataset.theme === 'light';
    mermaid.initialize({
      startOnLoad: false,
      theme: 'base',
      themeVariables: isLight ? LIGHT_THEME_VARS : DARK_THEME_VARS,
    });
    let index = 0;
    for (const el of diagrams) {
      index += 1;
      el.removeAttribute('data-processed');
      el.textContent = el.dataset.mermaidSrc;
      try {
        const { svg, bindFunctions } = await mermaid.render(
          `nanogate-mermaid-${index}`,
          el.dataset.mermaidSrc,
        );
        el.innerHTML = svg;
        bindFunctions?.(el);
      } catch (err) {
        // Keep the source text visible if a single diagram fails to render.
        console.error('Mermaid render failed', err);
      }
    }
    diagrams.forEach((el) => {
      const svg = el.querySelector('svg');
      if (svg) {
        svg.style.display = 'block';
        svg.style.margin = '0 auto';
        svg.style.maxWidth = '100%';
        svg.style.height = 'auto';
      }
    });
  };

  await draw();

  if (!window.__nanogateMermaidObserver) {
    window.__nanogateMermaidObserver = new MutationObserver((mutations) => {
      if (mutations.some((m) => m.attributeName === 'data-theme')) {
        draw();
      }
    });
    window.__nanogateMermaidObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme'],
    });
  }
};

document.addEventListener('DOMContentLoaded', renderMermaid);
document.addEventListener('astro:page-load', renderMermaid);
