// Cytoscape helpers shared by the Graph and Projects map screens.
import cytoscape, { type Core, type StylesheetJson } from 'cytoscape';
import { useEffect, useRef } from 'preact/hooks';

export interface CyColors {
  text: string;
  muted: string;
  border: string;
  panel: string;
  accent: string;
}

export function themeColors(): CyColors {
  const s = getComputedStyle(document.documentElement);
  const v = (n: string) => s.getPropertyValue(n).trim();
  return { text: v('--text'), muted: v('--muted'), border: v('--border'), panel: v('--panel'), accent: v('--accent') };
}

/**
 * Creates a Cytoscape instance in the returned container ref, restyles it
 * when the theme changes and destroys it on unmount.
 */
export function useCytoscape(style: (c: CyColors) => StylesheetJson, onReady: (cy: Core) => void) {
  const ref = useRef<HTMLDivElement>(null);
  const cyRef = useRef<Core | null>(null);
  useEffect(() => {
    if (!ref.current) return;
    const cy = cytoscape({
      container: ref.current,
      style: style(themeColors()),
      minZoom: 0.1,
      maxZoom: 3,
      wheelSensitivity: 0.3,
      boxSelectionEnabled: false,
    });
    cyRef.current = cy;
    onReady(cy);
    const obs = new MutationObserver(() => cy.style(style(themeColors())));
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    // The side panel narrows the canvas; Cytoscape must re-measure it.
    const ro = new ResizeObserver(() => cy.resize());
    ro.observe(ref.current);
    return () => {
      obs.disconnect();
      ro.disconnect();
      cy.destroy();
      cyRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return { ref, cyRef };
}

export function truncate(s: string, n: number): string {
  return s.length > n ? s.slice(0, n - 1) + '…' : s;
}
