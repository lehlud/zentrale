import { WasmBridge, type CellData } from "@wterm/dom";

const blankCell: CellData = { char: 32, fg: 256, bg: 256, flags: 0, width: 1 };

export async function loadTerminalCore() {
  const core = await WasmBridge.load();
  const read = core.getScrollbackCell.bind(core);
  // WTerm renders to the current width even when a history row is shorter.
  // Cells past that row's length have no backing storage in WASM.
  core.getScrollbackCell = (row, col) =>
    col >= 0 && col < core.getScrollbackLineLen(row)
      ? read(row, col)
      : blankCell;
  return core;
}
