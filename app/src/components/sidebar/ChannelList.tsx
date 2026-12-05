import type { Channel } from "../../types";
import type { OpenPRHandler } from "../shared/OpenPRs";
import { ChannelItem } from "./ChannelItem";
import type { PillKind } from "./pills";
import type { ThreadReorder } from "./ThreadItem";

interface ChannelListProps {
  dmChannel: Channel | undefined;
  topLevel: Channel[];
  selectedId: string | null;
  onSelect: (id: string) => void;
  onCreateThread: (parentId: string, name: string) => void;
  onCreateWorktree?: (channelId: string, branch: string) => void;
  onOpenPR?: OpenPRHandler;
  /** Imports an existing worktree of the channel's repo as a thread. */
  onImportWorktree?: (channelId: string, worktreePath: string) => void;
  threadReorder?: ThreadReorder;
  onOpenConfig?: (dirPath: string) => void;
  onContextMenu: (e: React.MouseEvent, channel: Channel) => void;
  onDragStart: (channelId: string) => void;
  onDragOver: (e: React.DragEvent, channelId: string) => void;
  onDrop: (e: React.DragEvent, channelId: string) => void;
  onDragEnd: () => void;
  dragOverId: string | null;
  getFilteredThreads: (parentId: string) => Channel[];
  threadsByParent: Record<string, Channel[]>;
  selectMode: boolean;
  checkedIds: Set<string>;
  onToggleCheck: (id: string) => void;
  isRunningMapRef?: React.RefObject<Map<string, string>>;
  unreadIdsRef?: React.RefObject<Set<string>>;
  pillsRef?: React.RefObject<Map<PillKind, Set<string>>>;
  /** Shows every row open, collapsed or not, e.g. while a search or filter narrows the tree. */
  expandAll?: boolean;
}

export function ChannelList({
  dmChannel,
  topLevel,
  selectedId,
  onSelect,
  onCreateThread,
  onCreateWorktree,
  onOpenPR,
  onImportWorktree,
  threadReorder,
  onOpenConfig,
  onContextMenu,
  onDragStart,
  onDragOver,
  onDrop,
  onDragEnd,
  dragOverId,
  getFilteredThreads,
  threadsByParent,
  selectMode,
  checkedIds,
  onToggleCheck,
  isRunningMapRef,
  unreadIdsRef,
  pillsRef,
  expandAll,
}: ChannelListProps) {
  return (
    <>
      {dmChannel && (
        <ChannelItem
          key={dmChannel.id}
          channel={dmChannel}
          threads={getFilteredThreads(dmChannel.id)}
          threadsByParent={threadsByParent}
          selected={selectedId === dmChannel.id}
          selectedId={selectedId}
          onSelect={onSelect}
          onCreateThread={onCreateThread}
          onCreateWorktree={onCreateWorktree}
          onOpenPR={onOpenPR}
          onImportWorktree={onImportWorktree}
          threadReorder={threadReorder}
          onOpenConfig={onOpenConfig}
          onContextMenu={onContextMenu}
          onDragStart={onDragStart}
          onDragOver={onDragOver}
          onDrop={onDrop}
          onDragEnd={onDragEnd}
          isDragOver={dragOverId === dmChannel.id}
          pinned
          selectMode={selectMode}
          checkedIds={checkedIds}
          onToggleCheck={onToggleCheck}
          isRunningMapRef={isRunningMapRef}
          unreadIdsRef={unreadIdsRef}
          pillsRef={pillsRef}
          expandAll={expandAll}
        />
      )}
      {topLevel.map((channel) => (
        <ChannelItem
          key={channel.id}
          channel={channel}
          threads={getFilteredThreads(channel.id)}
          threadsByParent={threadsByParent}
          selected={selectedId === channel.id}
          selectedId={selectedId}
          onSelect={onSelect}
          onCreateThread={onCreateThread}
          onCreateWorktree={onCreateWorktree}
          onOpenPR={onOpenPR}
          onImportWorktree={onImportWorktree}
          threadReorder={threadReorder}
          onOpenConfig={onOpenConfig}
          onContextMenu={onContextMenu}
          onDragStart={onDragStart}
          onDragOver={onDragOver}
          onDrop={onDrop}
          onDragEnd={onDragEnd}
          isDragOver={dragOverId === channel.id}
          selectMode={selectMode}
          checkedIds={checkedIds}
          onToggleCheck={onToggleCheck}
          isRunningMapRef={isRunningMapRef}
          unreadIdsRef={unreadIdsRef}
          pillsRef={pillsRef}
          expandAll={expandAll}
        />
      ))}
    </>
  );
}
