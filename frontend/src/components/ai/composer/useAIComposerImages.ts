import { useCallback, useState } from 'react';
import type * as React from 'react';
import * as AppGo from '../../../../bindings/lumeterm/internal/wailsapp/app';
import {
  compressImageDataUrl,
  maxComposerImages,
  readAndCompressImageFile,
} from './composerTypes.ts';

interface UseAIComposerImagesOptions {
  isComposerBlocked: boolean;
  normalizedImages: string[];
  setImages: (updater: string[] | ((prev: string[]) => string[])) => void;
  insertTextAtSelection: (insertedText: string) => void;
}

export function useAIComposerImages({
  isComposerBlocked,
  normalizedImages,
  setImages,
  insertTextAtSelection,
}: UseAIComposerImagesOptions) {
  const [isDraggingOver, setIsDraggingOver] = useState(false);
  const appendImageFiles = useCallback(async (files: FileList | File[] | null) => {
    if (isComposerBlocked) {
      return;
    }
    const imageFiles = Array.from(files || []).filter((file) => file && typeof file.type === 'string' && file.type.startsWith('image/'));
    if (imageFiles.length === 0) {
      return;
    }
    const availableSlots = Math.max(0, maxComposerImages - normalizedImages.length);
    if (availableSlots === 0) {
      return;
    }
    const nextImages = await Promise.all(imageFiles.slice(0, availableSlots).map((file) => readAndCompressImageFile(file)));
    const validImages = nextImages.filter((item) => typeof item === 'string' && item.trim());
    if (validImages.length === 0) {
      return;
    }
    setImages((prev) => [...prev, ...validImages]);
  }, [isComposerBlocked, normalizedImages.length, setImages]);

  // 走 Go 侧系统对话框：WebView2 内置文件选择器关闭后会导致窗口焦点恢复失败并退出应用
  const handleSelectImages = useCallback(async () => {
    if (isComposerBlocked) {
      return;
    }
    const availableSlots = Math.max(0, maxComposerImages - normalizedImages.length);
    if (availableSlots === 0) {
      return;
    }
    let selected: string[] = [];
    try {
      selected = await AppGo.SelectAIComposerImages();
    } catch {
      return;
    }
    if (!Array.isArray(selected) || selected.length === 0) {
      return;
    }
    const nextImages = await Promise.all(selected.slice(0, availableSlots).map((item) => compressImageDataUrl(item)));
    const validImages = nextImages.filter((item) => typeof item === 'string' && item.trim());
    if (validImages.length === 0) {
      return;
    }
    setImages((prev) => [...prev, ...validImages]);
  }, [isComposerBlocked, normalizedImages.length, setImages]);

  const handleRemoveImage = useCallback((targetIndex: number) => {
    setImages((prev) => prev.filter((_, index) => index !== targetIndex));
  }, [setImages]);

  const handlePaste = useCallback(async (event: React.ClipboardEvent) => {
    if (isComposerBlocked) {
      return;
    }
    const imageFiles = Array.from(event.clipboardData?.items || [])
      .filter((item) => item.kind === 'file' && typeof item.type === 'string' && item.type.startsWith('image/'))
      .map((item) => item.getAsFile())
      .filter((file): file is File => !!file);
    if (imageFiles.length === 0) {
      return;
    }
    event.preventDefault();
    const pastedText = event.clipboardData?.getData('text/plain') || '';
    if (pastedText) {
      insertTextAtSelection(pastedText);
    }
    await appendImageFiles(imageFiles);
  }, [appendImageFiles, insertTextAtSelection, isComposerBlocked]);

  const handleDragEnter = useCallback((event: React.DragEvent) => {
    event.preventDefault();
    if (!isComposerBlocked) {
      setIsDraggingOver(true);
    }
  }, [isComposerBlocked]);

  const handleDragOver = useCallback((event: React.DragEvent) => {
    event.preventDefault();
    if (!isComposerBlocked) {
      event.dataTransfer.dropEffect = 'copy';
      setIsDraggingOver(true);
    }
  }, [isComposerBlocked]);

  const handleDragLeave = useCallback((event: React.DragEvent) => {
    event.preventDefault();
    if (event.currentTarget === event.target) {
      setIsDraggingOver(false);
    }
  }, []);

  const handleDrop = useCallback(async (event: React.DragEvent) => {
    event.preventDefault();
    setIsDraggingOver(false);
    if (isComposerBlocked) {
      return;
    }
    await appendImageFiles(event.dataTransfer?.files || []);
  }, [appendImageFiles, isComposerBlocked]);

  return {
    isDraggingOver,
    handleSelectImages,
    handleRemoveImage,
    handlePaste,
    handleDragEnter,
    handleDragOver,
    handleDragLeave,
    handleDrop,
  };
}
