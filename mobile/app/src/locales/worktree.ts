export const worktreeZh = {
  'worktree.local': '本机 · {name}',
  'worktree.toggle': '独立工作树',
  'worktree.current': '当前分支',
  'worktree.start': '起始分支',
  'worktree.choose': '选择分支',
  'worktree.loading': '正在读取本地分支…',
  'worktree.missing': '工作树暂不可用。请刷新分支，或关闭开关以使用原目录。',
  'worktree.refresh': '刷新分支',
  'worktree.hint': '发送首条消息时，从所选提交创建独立工作树。原目录的未提交更改不会带入。',
  'worktree.detached': '发送时创建工作树，初始为分离 HEAD。',
  'worktree.create': '发送首条消息时创建工作树。',
} as const

export const worktreeEn: Record<keyof typeof worktreeZh, string> = {
  'worktree.local': 'Local · {name}',
  'worktree.toggle': 'Separate worktree',
  'worktree.current': 'Current branch',
  'worktree.start': 'Starting branch',
  'worktree.choose': 'Choose a branch',
  'worktree.loading': 'Reading local branches…',
  'worktree.missing': 'Worktree unavailable. Refresh branches or turn this off to use the original directory.',
  'worktree.refresh': 'Refresh branches',
  'worktree.hint': 'Your first message creates a worktree from the selected commit. Uncommitted changes stay in the original directory.',
  'worktree.detached': 'Sending creates a worktree with a detached HEAD.',
  'worktree.create': 'Your first message creates the worktree.',
}
