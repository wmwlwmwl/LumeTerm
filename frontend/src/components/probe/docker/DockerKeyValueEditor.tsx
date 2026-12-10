import { Plus, Trash2 } from 'lucide-react';
import { t } from '../../../i18n.ts';
import { Button } from '../../ui';
import type { DockerKeyValueRow } from './dockerTypes.ts';

export default function DockerKeyValueEditor({
  items,
  onChange,
}: {
  items: DockerKeyValueRow[];
  onChange: (items: DockerKeyValueRow[]) => void;
}) {
  const update = (index: number, patch: Partial<DockerKeyValueRow>) => {
    onChange(items.map((item, itemIndex) => (itemIndex === index ? { ...item, ...patch } : item)));
  };
  return (
    <div className="docker-kv-editor">
      {items.map((item, index) => (
        <div className="docker-row" key={index}>
          <input className="docker-input" value={item.Key} placeholder={t('名称')} onChange={(event) => update(index, { Key: event.target.value })} />
          <input className="docker-input" value={item.Value} placeholder={t('值')} onChange={(event) => update(index, { Value: event.target.value })} />
          <Button size="icon" variant="ghost" aria-label={t('删除')} onClick={() => onChange(items.filter((_, itemIndex) => itemIndex !== index))}>
            <Trash2 size={13} />
          </Button>
        </div>
      ))}
      <Button size="sm" variant="ghost" onClick={() => onChange([...items, { Key: '', Value: '' }])}>
        <Plus size={13} /> {t('添加')}
      </Button>
    </div>
  );
}
