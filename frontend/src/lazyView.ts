import { defineAsyncComponent, h, type Component } from "vue";
import { t } from "./i18n";

// Local chunks ship inside PKP. A failed read should leave a way to recover,
// just like a failure to load the workspace on a shortcut launch.
export function lazyView<T extends Component>(loader: () => Promise<{ default: T }>) {
  return defineAsyncComponent<T>({
    loader,
    errorComponent: () => h("button", { class: "pill", onClick: () => location.reload() }, t("重试")),
  });
}
