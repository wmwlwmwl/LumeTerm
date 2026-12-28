import { useRef, useState } from 'react';
import { ChevronDown, Folder } from 'lucide-react';
import { Z } from '../../constants/zIndex.ts';
import { useTranslation } from '../../i18n.ts';
import { clampMenuPosition } from '../../utils/menuPosition.ts';
import { extractQuickCommandParams } from '../../utils/quickCommandParams.ts';
import Tiptop from '../Tiptop.tsx';
import { Button, MenuList, MenuPanel, Modal, type MenuItem } from '../ui';
import {
  collectGroups,
  inputClass,
  type QuickCommandDialogState,
} from './quickCommandTypes.ts';

export interface QuickCommandDialogProps {
  dialog: QuickCommandDialogState | null;
  setDialog: (dialog: QuickCommandDialogState | null) => void;
  dlgName: string;
  setDlgName: (name: string) => void;
  dlgCmd: string;
  setDlgCmd: React.Dispatch<React.SetStateAction<string>>;
  dlgAddCR: boolean;
  setDlgAddCR: (addCR: boolean) => void;
  handleDlgSave: () => Promise<void>;
}

export function QuickCommandDialog({
  dialog,
  setDialog,
  dlgName,
  setDlgName,
  dlgCmd,
  setDlgCmd,
  dlgAddCR,
  setDlgAddCR,
  handleDlgSave,
}: QuickCommandDialogProps) {
  const { t } = useTranslation();
  const [showGroupPicker, setShowGroupPicker] = useState(false);
  const [groupPickerPos, setGroupPickerPos] = useState({ left: 0, top: 0, width: 0, maxHeight: 220 });
  const groupPickerRef = useRef<HTMLButtonElement>(null);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);

  if (!dialog) return null;

  const commandDialog = dialog.type === 'add' || dialog.type === 'edit' ? dialog : null;
  const groups = commandDialog ? [{ path: '', label: t('根目录') }, ...collectGroups(commandDialog.sourceList, t('文件夹'))] : [];
  const closeGroupPicker = () => {
    setShowGroupPicker(false);
    groupPickerRef.current?.focus();
  };
  const closeDialog = () => {
    if (savingRef.current) return;
    setShowGroupPicker(false);
    setDialog(null);
  };
  const saveDialog = async () => {
    if (savingRef.current || !dlgName.trim() || (commandDialog && !dlgCmd.trim())) return;
    savingRef.current = true;
    setSaving(true);
    setShowGroupPicker(false);
    try {
      await handleDlgSave();
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  const insertParam = (n: number) => {
    const tag = `[p#${n} ${t('参数')}${n}]`;
    setDlgCmd((prev) => prev + tag);
  };

  return (
    <Modal
      open
      zIndex={Z.DIALOG}
      onClose={showGroupPicker ? closeGroupPicker : closeDialog}
      hideClose={saving}
      panelClassName="max-w-[480px]"
      title={
        dialog.type === 'addGroup' ? t('添加分组')
          : dialog.type === 'editGroup' ? t('重命名分组')
            : dialog.type === 'add' ? t('添加命令')
              : t('编辑命令')
      }
      footer={(
        <>
          <Button
            variant="secondary"
            size="sm"
            onClick={closeDialog}
            disabled={saving}
          >
            {t('取消')}
          </Button>
          <Button
            variant="primary"
            size="sm"
            onClick={saveDialog}
            disabled={saving || !dlgName.trim() || Boolean(commandDialog && !dlgCmd.trim())}
          >
            {t('保存')}
          </Button>
        </>
      )}
    >
      {commandDialog && (
        <div>
          <label id="qc-dlg-group-label" htmlFor="qc-dlg-group" className="block mb-1 text-xs text-secondary">
            {commandDialog.type === 'add' ? t('添加到:') : t('分组')}
          </label>
          <Button
            ref={groupPickerRef}
            id="qc-dlg-group"
            size="sm"
            aria-haspopup="menu"
            aria-expanded={showGroupPicker}
            aria-labelledby="qc-dlg-group-label qc-dlg-group-value"
            disabled={saving}
            onClick={(e) => {
              const { left, bottom, width } = e.currentTarget.getBoundingClientRect();
              const maxHeight = Math.min(220, window.innerHeight - 16);
              const { x, y } = clampMenuPosition(left, bottom + 4, width, Math.min(maxHeight, groups.length * 28 + 10));
              setGroupPickerPos({ left: x, top: y, width, maxHeight });
              setShowGroupPicker((prev) => !prev);
            }}
            className="w-full justify-between"
          >
            <span id="qc-dlg-group-value" className="truncate">
              {groups.find(({ path }) => path === commandDialog.targetGroupPath)?.label}
            </span>
            <ChevronDown size={13} className="shrink-0" />
          </Button>
        </div>
      )}

      <div>
        <label htmlFor="qc-dlg-name" className="block mb-1 text-xs text-secondary">{t('名称')}</label>
        <input
          id="qc-dlg-name"
          name="qc-dlg-name"
          type="text"
          autoComplete="off"
          value={dlgName}
          onChange={(e) => setDlgName(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); void saveDialog(); } }}
          disabled={saving}
          autoFocus
          className={inputClass}
          placeholder={dialog.type === 'addGroup' || dialog.type === 'editGroup' ? t('如：系统监控') : t('如：查看内存')}
        />
      </div>

      {commandDialog && (
        <div>
          <div className="flex justify-between items-center mb-1">
            <label htmlFor="qc-dlg-cmd" className="block text-xs text-secondary">{t('命令')}</label>
            <div className="flex gap-[3px]">
              {[1, 2, 3, 4, 5].map((n) => (
                <Tiptop key={n} text={t('插入参数 p#') + n}>
                  <button
                    onClick={() => insertParam(n)}
                    disabled={saving}
                    aria-label={t('插入参数 p#') + n}
                    className="bg-transparent border border-line rounded-[var(--radius-sm)] text-secondary text-[10px] cursor-pointer px-1.5 py-px font-mono transition-colors duration-[80ms] hover:bg-hover hover:text-primary"
                  >
                    {t('参数')}{n}
                  </button>
                </Tiptop>
              ))}
            </div>
          </div>
          <textarea
            id="qc-dlg-cmd"
            name="qc-dlg-cmd"
            value={dlgCmd}
            onChange={(e) => setDlgCmd(e.target.value)}
            disabled={saving}
            rows={3}
            className={`${inputClass} resize-vertical font-mono leading-normal min-h-[70px]`}
            placeholder={t('如：free -m')}
          />

          {extractQuickCommandParams(dlgCmd).length > 0 && (
            <div className="mt-1 text-xs text-warning">
              {t('含')} {extractQuickCommandParams(dlgCmd).length} {t('个动态参数：')}{extractQuickCommandParams(dlgCmd).map((p) => `[p#${p.num}${p.label ? ' ' + p.label : ''}]`).join(', ')}
            </div>
          )}
        </div>
      )}

      {commandDialog && (
        <label className="flex items-center gap-1.5 cursor-pointer text-sm text-secondary">
          <input
            type="checkbox"
            name="qc-dlg-cr"
            checked={dlgAddCR}
            onChange={(e) => setDlgAddCR(e.target.checked)}
            disabled={saving}
            className="accent-success"
          />
          {t('末尾添加回车符CR')}
        </label>
      )}

      {commandDialog && showGroupPicker && (
        <>
          <div
            onClick={closeGroupPicker}
            style={{ position: 'fixed', inset: 0, zIndex: Z.SUBMENU_BACKDROP }}
          />
          <MenuPanel
            minWidth={0}
            className="fixed"
            style={{ ...groupPickerPos, zIndex: Z.SUBMENU }}
          >
            <MenuList
              items={groups.map<MenuItem>(({ label, path }) => ({
                label,
                icon: <Folder size={14} />,
                onSelect: () => setDialog({ ...commandDialog, targetGroupPath: path }),
              }))}
              onClose={closeGroupPicker}
            />
          </MenuPanel>
        </>
      )}
    </Modal>
  );
}
