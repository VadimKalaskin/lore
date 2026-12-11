// Cytoscape helpers shared by the Graph and Projects map screens.
import cytoscape, { type Core, type StylesheetJson } from 'cytoscape';
import fcose, { type FcoseLayoutOptions } from 'cytoscape-fcose';
import { useEffect, useRef } from 'react';

// fCoSE: spectral + force layout; faster than built-in cose and far
// better at keeping dense clusters (and their labels) apart.
cytoscape.use(fcose);
export type { FcoseLayoutOptions };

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

/**
 * Fits the graph into the viewport with padding, never zooming in past
 * maxZoom: a handful of nodes should look normal-sized, not blown up.
 */
export function fitCapped(cy: Core, padding: number, maxZoom: number, center?: cytoscape.CollectionArgument) {
  cy.fit(undefined, padding);
  if (cy.zoom() > maxZoom) {
    cy.zoom(maxZoom);
    cy.center(center);
  }
}

/** Marks the hovered node with the `hover` class (styles show its full label). */
export function bindHover(cy: Core) {
  cy.on('mouseover', 'node', (e) => void e.target.addClass('hover'));
  cy.on('mouseout', 'node', (e) => void e.target.removeClass('hover'));
}
