import { describe, expect, it } from 'vitest';
import { thoughtSummary, toolSummary } from './toolSummary';

describe('toolSummary', () => {
  it('优先取 RawInput.command 并压缩空白', () => {
    expect(
      toolSummary({
        ToolCallID: '1',
        RawInput: { command: '  npm   test\n -- --run ', description: '跑测试' },
      }),
    ).toBe('npm test -- --run');
  });

  it('取路径字段', () => {
    expect(toolSummary({ ToolCallID: '1', RawInput: { file_path: 'D:\\proj\\a.ts' } })).toBe(
      'D:\\proj\\a.ts',
    );
  });

  it('无已知字段时取首个非空字符串', () => {
    expect(toolSummary({ ToolCallID: '1', RawInput: { foo: 1, bar: '  hello  ' } })).toBe('hello');
  });

  it('无 RawInput 时取文本内容首行', () => {
    expect(
      toolSummary({
        ToolCallID: '1',
        Content: [
          { type: 'content', content: { type: 'text', text: '\n  第一行结果\n第二行' } },
        ],
      }),
    ).toBe('第一行结果');
  });

  it('无可用数据返回空串', () => {
    expect(toolSummary({ ToolCallID: '1' })).toBe('');
  });
});

describe('thoughtSummary', () => {
  it('压缩空白为单行', () => {
    expect(thoughtSummary('第一行\n\n  第二行\t结束')).toBe('第一行 第二行 结束');
    expect(thoughtSummary(undefined)).toBe('');
  });
});
