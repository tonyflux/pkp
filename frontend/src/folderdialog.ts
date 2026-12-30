import { Dialogs } from "@wailsio/runtime";
import { onWindows } from "./dom";
import { t } from "./i18n";
import type { FolderChoice } from "../bindings/github.com/tonyflux/pkp/internal/services/models";

// Search trails are hints only. The backend checks the live path on use.
export function outsideCredentials(folder: FolderChoice): boolean {
  return folder.trail?.[0]?.name !== ".pkp";
}

export async function pickLocalDirectory(options: Pick<Dialogs.OpenFileDialogOptions, "Title" | "Directory" | "ShowHiddenFiles">): Promise<string> {
  try {
    return await Dialogs.OpenFile({
      ...options,
      // On Windows a moved or disconnected starting directory can prevent the dialog from opening.
      Directory: onWindows ? undefined : options.Directory,
      CanChooseFiles: false, CanChooseDirectories: true, CanCreateDirectories: true,
      ButtonText: t("选择"),
    });
  } catch (cause) {
    // Wails reports Windows folder-dialog cancellation as an error rather than an empty path.
    if (onWindows && cause instanceof Error && cause.message.endsWith(": cancelled by user")) return "";
    throw cause;
  }
}
