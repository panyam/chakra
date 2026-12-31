// Block is a fenced code block of a message.
export interface Block {
  // lang is the first word after the fence, such as go or mermaid.
  lang: string;
  text: string;
  // dark is true when the view has a dark background.
  dark: boolean;
}

// BlockType draws one kind of block.
export interface BlockType {
  // whole keeps a long message from showing only part of this block, for a
  // block that makes no sense in part.
  whole?: boolean;
  // draw returns the element to show in place of the source, or null to keep
  // the source. The view shows the source until draw finishes, and also when
  // it throws. A block's text comes from a model, so draw must not trust it.
  // Import a large library inside draw, so it loads with the first block that
  // needs it.
  // draw may get only the first lines of a long block. See whole.
  draw(block: Block): Node | null | Promise<Node | null>;
}

const types = new Map<string, BlockType>();

// registerBlock sets how blocks of a language are drawn, in every chat view on
// the page. It replaces an earlier type for the same language. Call it before
// a message with such a block shows.
export function registerBlock(lang: string, type: BlockType): void {
  types.set(lang.toLowerCase(), type);
}

// blockType is how a language is drawn, or undefined to show the source.
export function blockType(lang: string): BlockType | undefined {
  return types.get(lang.toLowerCase());
}
