import { unzipSync, zipSync } from "fflate";

const workbook = new URL("https://xlsx.invalid/xl/workbook.xml");
const workbookRelationships = "xl/_rels/workbook.xml.rels";
const contentTypes = "[Content_Types].xml";
const sharedStringsPart = "xl/sharedStrings.xml";
const packageRelationships =
  "http://schemas.openxmlformats.org/package/2006/relationships";
const officeRelationships =
  "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
const spreadsheet = "http://schemas.openxmlformats.org/spreadsheetml/2006/main";
const maxExpandedBytes = 128 * 1024 * 1024;
const encoder = new TextEncoder();

function xmlText(bytes: Uint8Array) {
  const encoding =
    bytes[0] === 0xff && bytes[1] === 0xfe
      ? "utf-16le"
      : bytes[0] === 0xfe && bytes[1] === 0xff
        ? "utf-16be"
        : "utf-8";
  return new TextDecoder(encoding, { fatal: true }).decode(bytes);
}

function xmlDocument(text: string) {
  const document = new DOMParser().parseFromString(text, "application/xml");
  if (document.doctype || document.querySelector("parsererror")) {
    throw new Error("Invalid XLSX XML");
  }
  return document;
}

function xmlBytes(document: Document) {
  return encoder.encode(
    new XMLSerializer().serializeToString(document.documentElement),
  );
}

function workbookPart(relationship: Element) {
  if (relationship.getAttribute("TargetMode") === "External") {
    throw new Error("External XLSX workbook part");
  }
  const url = new URL(relationship.getAttribute("Target") ?? "", workbook);
  if (url.origin !== workbook.origin || url.search || url.hash) {
    throw new Error("Invalid XLSX workbook part");
  }
  return decodeURIComponent(url.pathname.slice(1));
}

// The pinned x2t converter can reuse neighboring cell values when reading
// inline strings. Convert their storage in a preview-only copy and keep the
// worksheets, styles, comments, and other package parts otherwise intact.
export function prepareXlsxPreview(bytes: ArrayBuffer): ArrayBuffer {
  const input = new Uint8Array(bytes);
  if (input[0] !== 0x50 || input[1] !== 0x4b) return bytes;

  let expanded = 0;
  const unpack = (include: (name: string) => boolean) =>
    unzipSync(input, {
      filter: ({ name, originalSize, size, compression }) => {
        if (!include(name)) return false;
        expanded += compression === 0 ? size : originalSize;
        if (expanded > maxExpandedBytes) {
          throw new Error("Expanded XLSX exceeds preview limit");
        }
        return true;
      },
    });
  const metadata = unpack(
    (name) => name === workbookRelationships || name === contentTypes,
  );
  if (!metadata[workbookRelationships] || !metadata[contentTypes]) return bytes;

  const relationships = xmlDocument(xmlText(metadata[workbookRelationships]));
  const links = Array.from(
    relationships.getElementsByTagNameNS(packageRelationships, "Relationship"),
  );
  const stringsLink = links.find(
    (link) =>
      link.getAttribute("Type") === officeRelationships + "/sharedStrings",
  );
  const stringsName = stringsLink
    ? workbookPart(stringsLink)
    : sharedStringsPart;
  const sheetNames = new Set(
    links
      .filter(
        (link) =>
          link.getAttribute("Type") === officeRelationships + "/worksheet",
      )
      .map(workbookPart),
  );
  const sheets = unpack((name) => sheetNames.has(name));
  const replacements = { ...metadata, ...sheets };
  let strings: Document | undefined;
  let nextIndex = 0;
  let extensions: Element | null = null;

  for (const [name, data] of Object.entries(sheets)) {
    const source = xmlText(data);
    if (!source.includes("inlineStr")) continue;
    const sheet = xmlDocument(source);
    let modified = false;
    for (const cell of sheet.getElementsByTagNameNS(spreadsheet, "c")) {
      if (cell.getAttribute("t") !== "inlineStr") continue;
      const inline = Array.from(cell.children).find(
        (node) => node.namespaceURI === spreadsheet && node.localName === "is",
      );
      if (!inline) continue;

      if (!strings) {
        strings = stringsLink
          ? xmlDocument(
              xmlText(unpack((name) => name === stringsName)[stringsName]),
            )
          : document.implementation.createDocument(spreadsheet, "sst");
        nextIndex = strings.getElementsByTagNameNS(spreadsheet, "si").length;
        const last = strings.documentElement.lastElementChild;
        if (last?.localName === "extLst") extensions = last;
      }
      const item = strings.createElementNS(spreadsheet, "si");
      for (const node of inline.childNodes) {
        item.append(strings.importNode(node, true));
      }
      strings.documentElement.insertBefore(item, extensions);

      const value = sheet.createElementNS(spreadsheet, "v");
      value.textContent = String(nextIndex++);
      cell.setAttribute("t", "s");
      inline.replaceWith(value);
      modified = true;
    }
    if (modified) replacements[name] = xmlBytes(sheet);
  }

  if (!strings) return bytes;
  // Both counts are optional. Existing shared-string indices stay in place.
  strings.documentElement.removeAttribute("count");
  strings.documentElement.removeAttribute("uniqueCount");
  replacements[stringsName] = xmlBytes(strings);

  if (!stringsLink) {
    const ids = new Set(links.map((link) => link.getAttribute("Id")));
    let id = "rIdZentraleSharedStrings";
    while (ids.has(id)) id += "_";
    const link = relationships.createElementNS(
      packageRelationships,
      "Relationship",
    );
    link.setAttribute("Id", id);
    link.setAttribute("Type", officeRelationships + "/sharedStrings");
    link.setAttribute("Target", "sharedStrings.xml");
    relationships.documentElement.append(link);
    replacements[workbookRelationships] = xmlBytes(relationships);

    const types = xmlDocument(xmlText(metadata[contentTypes]));
    const override = types.createElementNS(
      types.documentElement.namespaceURI,
      "Override",
    );
    override.setAttribute("PartName", "/" + stringsName);
    override.setAttribute(
      "ContentType",
      "application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml",
    );
    types.documentElement.append(override);
    replacements[contentTypes] = xmlBytes(types);
  }
  const otherParts = unpack((name) => !Object.hasOwn(replacements, name));
  return zipSync({ ...otherParts, ...replacements }, { level: 1 })
    .buffer as ArrayBuffer;
}
