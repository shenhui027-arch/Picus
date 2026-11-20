/**
 * Shared parts for editing the site catalog from a module's own page. Each module keeps its form;
 * these give every one of them the same source badge, save confirmation, field errors, history,
 * restore and config-file view. Data and mutations are in `lib/catalog`. See `README.md` here.
 */
export { ChangeLine, ChangeList, matchSpec, useFormatValue, type FieldSpec } from './describe';
export {
  ConfigFileDialog, EntryMenu, IssueList, RestoreDialog, SaveDialog, SourceBadge, TryPanel, VersionHistory,
  restoreTarget, useAppliedText, useCanEditCatalog, useEntrySave, useSavedToast,
} from './parts';
export { AppendTags } from './AppendTags';
