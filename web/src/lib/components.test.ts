// SPDX-License-Identifier: AGPL-3.0-or-later
// Template rules for every component. The linter reads only a component's
// `<script>` block, so what the markup must not do is checked here, on the tree
// Svelte's own parser produces.
import { describe, it, expect } from 'vitest';
import { parse } from 'svelte/compiler';

const sources = import.meta.glob<string>('/src/**/*.svelte', {
  query: '?raw',
  import: 'default',
  eager: true
});

// `{@html}` writes a string into the page unescaped. A component is listed here
// only when that string can never carry input from a user or the server.
const RAW_HTML_ALLOWED = new Map([
  ['/src/lib/Icon.svelte', 'path data from the constant icon table in the same file']
]);

// Svelte has its own elements for these; written as plain tags they are inert markup.
const SPECIAL_ELEMENTS = new Set(['head', 'body', 'window', 'document', 'element', 'options']);

type Node = { type: string; start: number; end: number } & Record<string, unknown>;

function isNode(value: unknown): value is Node {
  return (
    typeof value === 'object' &&
    value !== null &&
    typeof (value as { type?: unknown }).type === 'string' &&
    typeof (value as { start?: unknown }).start === 'number'
  );
}

function children(node: object): Node[] {
  const out: Node[] = [];
  for (const value of Object.values(node)) {
    if (Array.isArray(value)) out.push(...value.filter(isNode));
    else if (isNode(value)) out.push(value);
    else if (typeof value === 'object' && value !== null && 'nodes' in value) {
      out.push(...children(value));
    }
  }
  return out;
}

function walk(node: Node, visit: (node: Node) => void): void {
  visit(node);
  for (const child of children(node)) walk(child, visit);
}

function identifiers(node: Node | null | undefined): Set<string> {
  const names = new Set<string>();
  if (node) {
    walk(node, (n) => {
      if (n.type === 'Identifier' && typeof n.name === 'string') names.add(n.name);
    });
  }
  return names;
}

type Component = { file: string; source: string; markup: Node[]; scripts: Node[] };

const components: Component[] = Object.entries(sources).map(([file, source]) => {
  const root = parse(source, { modern: true, filename: file });
  return {
    file,
    source,
    markup: children(root.fragment),
    scripts: ([root.instance?.content, root.module?.content] as unknown[]).filter(isNode)
  };
});

function findings(check: (component: Component, report: (node: Node) => void) => void): string[] {
  const found: string[] = [];
  for (const component of components) {
    check(component, (node) => {
      const line = component.source.slice(0, node.start).split('\n').length;
      found.push(`${component.file}:${line}`);
    });
  }
  return found;
}

function inMarkup(type: string, report: (component: Component, node: Node) => boolean): string[] {
  return findings((component, flag) => {
    for (const top of component.markup) {
      walk(top, (node) => {
        if (node.type === type && report(component, node)) flag(node);
      });
    }
  });
}

describe('component templates', () => {
  it('finds the components', () => {
    expect(components.length).toBeGreaterThan(50);
  });

  it('write raw HTML only where the string is a constant of the component', () => {
    expect(inMarkup('HtmlTag', (c) => !RAW_HTML_ALLOWED.has(c.file))).toEqual([]);
    for (const file of RAW_HTML_ALLOWED.keys()) {
      expect(Object.keys(sources), `${file} is listed but no longer exists`).toContain(file);
    }
  });

  it('leave no debugging tag behind', () => {
    expect(inMarkup('DebugTag', () => true)).toEqual([]);
  });

  it('leave no $inspect behind', () => {
    const inspected = findings((component, flag) => {
      for (const script of [...component.scripts, ...component.markup]) {
        walk(script, (node) => {
          if (node.type === 'Identifier' && node.name === '$inspect') flag(node);
        });
      }
    });
    expect(inspected).toEqual([]);
  });

  it('key every each block that names its item', () => {
    const unkeyed = inMarkup('EachBlock', (_c, node) => isNode(node.context) && !isNode(node.key));
    expect(unkeyed).toEqual([]);
  });

  it('make an each key from the item or its index', () => {
    const keyedOnSomethingElse = inMarkup('EachBlock', (_c, node) => {
      if (!isNode(node.key) || !isNode(node.context)) return false;
      const own = identifiers(node.context);
      if (typeof node.index === 'string') own.add(node.index);
      return ![...identifiers(node.key)].some((name) => own.has(name));
    });
    expect(keyedOnSomethingElse).toEqual([]);
  });

  it('repeat no condition in an if / else-if chain', () => {
    const repeated = inMarkup('IfBlock', (component, node) => {
      if (node.elseif === true) return false;
      const seen = new Set<string>();
      let block: Node | undefined = node;
      while (block) {
        const test = block.test as Node;
        const text = component.source.slice(test.start, test.end).replace(/\s+/g, ' ');
        if (seen.has(text)) return true;
        seen.add(text);
        const alternate = block.alternate;
        const next: Node[] = typeof alternate === 'object' && alternate ? children(alternate) : [];
        block = next.find((n) => n.type === 'IfBlock' && n.elseif === true);
      }
      return false;
    });
    expect(repeated).toEqual([]);
  });

  it('use the svelte: form of the special elements', () => {
    const plain = inMarkup(
      'RegularElement',
      (_c, node) => typeof node.name === 'string' && SPECIAL_ELEMENTS.has(node.name)
    );
    expect(plain).toEqual([]);
  });

  it('are written with runes, not the legacy reactive syntax', () => {
    const legacy = findings((component, flag) => {
      for (const script of component.scripts) {
        for (const statement of children(script)) {
          const label = statement.label as { name?: string } | undefined;
          if (statement.type === 'LabeledStatement' && label?.name === '$') flag(statement);
          const declaration = statement.declaration as Node | undefined;
          if (
            statement.type === 'ExportNamedDeclaration' &&
            declaration?.type === 'VariableDeclaration' &&
            declaration.kind === 'let'
          ) {
            flag(statement);
          }
        }
      }
    });
    expect(legacy).toEqual([]);
  });
});
