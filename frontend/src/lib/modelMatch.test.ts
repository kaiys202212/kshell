import { describe, expect, it } from 'vitest';
import { modelAvailableIn } from './modelMatch';

describe('modelAvailableIn', () => {
  it('精确命中', () => {
    expect(modelAvailableIn('m1', ['m1', 'm2'])).toBe(true);
  });
  it('kshell 前缀 ID 剥裸名命中（kshell:<plat>:<m>）', () => {
    expect(modelAvailableIn('m1', ['kshell:p1:m1'])).toBe(true);
  });
  it('agent 前缀形态尾段命中（custom-local:m1）', () => {
    expect(modelAvailableIn('m1', ['custom-local:m1'])).toBe(true);
  });
  it("'.'/'-' 归一宽松命中", () => {
    expect(modelAvailableIn('glm-5.3', ['glm-5-3'])).toBe(true);
  });
  it('未命中返回 false', () => {
    expect(modelAvailableIn('gone', ['m1', 'custom-local:m2'])).toBe(false);
  });
  it('空列表返回 false', () => {
    expect(modelAvailableIn('m1', [])).toBe(false);
  });
});
