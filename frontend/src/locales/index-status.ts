import type { Messages } from "./types";

// Saved assistant traces may contain this failure in any prior UI language.
export default {
  "本地索引还在建立，完成后才能查找": {
    tw: "本機索引仍在建立，完成後才能搜尋",
    en: "The local index is still being built; search once it's done",
    ja: "ローカルインデックスを作成中です。完了後に検索できます",
    ko: "로컬 인덱스를 만드는 중입니다. 완료된 후 검색할 수 있습니다",
  },
} satisfies Messages;
