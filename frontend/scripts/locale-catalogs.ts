import ts from "typescript";
import type { Plugin } from "vite";

// Propagate the index's language to its area imports. Keep each area a real
// module so plural helpers retain their scope and Vite can tree-shake them.
export function localeCatalogs(): Plugin {
  return {
    name: "locale-catalogs",
    apply: "build",
    enforce: "pre",
    async resolveId(source, importer) {
      if (!importer?.includes("/locales/index.ts?lang=") || !source.startsWith("./")) return;
      const area = await this.resolve(source, importer);
      if (area) return area.id + importer.slice(importer.indexOf("?"));
    },
    transform(code, id) {
      const [file, field] = id.split("?lang=");
      if (!field || !file.includes("/locales/") || file.endsWith("/index.ts")) return;
      const area = ts.createSourceFile(file, code, ts.ScriptTarget.Latest);
      let start = 0, output = "";
      function visit(node: ts.Node) {
        if (ts.isPropertyAssignment(node) && ts.isObjectLiteralExpression(node.initializer)) {
          const entry = node.initializer;
          const value = entry.properties.find(p => p.name && ts.isIdentifier(p.name) && p.name.text === field);
          if (!value || !ts.isPropertyAssignment(value)) throw new Error(`${id}: missing ${field} on ${node.name.getText(area)}`);
          output += code.slice(start, entry.getStart(area)) + value.initializer.getText(area);
          start = entry.end;
          return;
        }
        ts.forEachChild(node, visit);
      }
      visit(area);
      return output + code.slice(start);
    },
  };
}
