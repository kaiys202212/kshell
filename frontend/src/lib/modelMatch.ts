// modelMatch：创建模型可用性校验（与后端 resolveRestoreModelID 同口径）。
// 平台/模型配置改动后，创建时预选的模型可能已不存在；未命中由调用方降级
// 跳过切换，会话保持 agent 自身默认。

// bareModelID 剥前缀取裸名："kshell:<plat>:<m>"、"custom-local:<m>" 等任意
// 命名空间前缀都取最后一个 ':' 或 '/' 之后的整段；无分隔（纯裸名）原样返回。
function bareModelID(id: string): string {
  const i = Math.max(id.lastIndexOf(':'), id.lastIndexOf('/'));
  return i >= 0 && i + 1 < id.length ? id.slice(i + 1) : id;
}

// looseEqual '.'/'-' 归一后相等（对齐后端 ModelIDLooseEqual）。
function looseEqual(a: string, b: string): boolean {
  return a === b || a.replace(/\./g, '-') === b.replace(/\./g, '-');
}

// modelAvailableIn 判断 modelID 在 agent 上报 ID 列表中是否可用：
// 精确 / 裸名（两侧剥前缀）/ 点号连字符宽松，任一命中即可用。
export function modelAvailableIn(modelID: string, ids: ReadonlyArray<string>): boolean {
  const bare = bareModelID(modelID);
  return ids.some((id) => {
    if (id === modelID || looseEqual(id, modelID)) return true;
    const other = bareModelID(id);
    return other === bare || looseEqual(other, bare);
  });
}
