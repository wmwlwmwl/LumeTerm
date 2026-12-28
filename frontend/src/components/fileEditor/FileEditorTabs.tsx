import { useTranslation } from '../../i18n.ts';
import { useTabDragReorder } from '../../hooks/useTabDragReorder.ts';
import TabItem from '../TabItem.tsx';
import type { TabDropSide } from '../../utils/tabReorder.ts';
import type { FileEditorFile } from './fileEditorTypes.ts';

export interface FileEditorTabsProps {
  files: FileEditorFile[];
  activeFile?: FileEditorFile;
  dirtyPaths: ReadonlySet<string>;
  onActivate: (path: string) => void;
  closeFileWithConfirm: (path: string) => Promise<void>;
  onReorder?: (draggedPath: string, targetPath: string, side: TabDropSide) => void;
}

export function FileEditorTabs({
  files,
  activeFile,
  dirtyPaths,
  onActivate,
  closeFileWithConfirm,
  onReorder,
}: FileEditorTabsProps) {
  const { t } = useTranslation();
  const { draggingId, getTabDragProps } = useTabDragReorder((draggedPath, targetPath, side) => {
    onReorder?.(draggedPath, targetPath, side);
  });
  if (files.length <= 1) return null;

  return (
    <div className="terminal-sub-tab-bar file-editor-tab-bar">
      <div className="terminal-sub-tab-scroll">
        {files.map((f) => {
          const isActive = f.path === activeFile?.path;
          const fModified = dirtyPaths.has(f.path);
          return (
            <TabItem
              key={f.path}
              active={isActive}
              dragging={draggingId === f.path}
              dragProps={getTabDragProps(f.path)}
              className="font-mono"
              title={f.path}
              onClick={() => onActivate(f.path)}
              close={{
                label: t('关闭'),
                iconSize: 11,
                onClose: () => { void closeFileWithConfirm(f.path); },
              }}
            >
              {fModified && (
                <span className="w-1.5 h-1.5 rounded-full bg-warning shrink-0" />
              )}
              <span className="truncate max-w-[180px]">{f.name}</span>
            </TabItem>
          );
        })}
      </div>
    </div>
  );
}
