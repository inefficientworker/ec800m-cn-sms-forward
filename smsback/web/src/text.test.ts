import assert from 'node:assert/strict';
import test from 'node:test';
import { countSmsSegments, parseHighlightTerms, tokenizeSmsContent } from './text.ts';

test('tokenizeSmsContent extracts scheme URLs, schemeless URLs, and numbers', () => {
  assert.deepEqual(
    tokenizeSmsContent('【测试银行】您的验证码是 482910，5分钟内有效，请勿泄露。'),
    [
      { type: 'text', text: '【测试银行】您的验证码是 ' },
      { type: 'number', text: '482910' },
      { type: 'text', text: '，' },
      { type: 'number', text: '5' },
      { type: 'text', text: '分钟内有效，请勿泄露。' },
    ],
  );

  assert.deepEqual(
    tokenizeSmsContent('请点击https://example.com/a?x=1&y=2，或访问 www.10086.cn/abc。'),
    [
      { type: 'text', text: '请点击' },
      { type: 'url', text: 'https://example.com/a?x=1&y=2', href: 'https://example.com/a?x=1&y=2' },
      { type: 'text', text: '，或访问 ' },
      { type: 'url', text: 'www.10086.cn/abc', href: 'https://www.10086.cn/abc' },
      { type: 'text', text: '。' },
    ],
  );
});

test('tokenizeSmsContent handles trailing punctuation, balanced parens, shortener links, and decimals', () => {
  assert.deepEqual(
    tokenizeSmsContent('(详情见 https://en.wikipedia.org/wiki/Foo_(bar))，金额128.50元，日期2026.12.14'),
    [
      { type: 'text', text: '(详情见 ' },
      {
        type: 'url',
        text: 'https://en.wikipedia.org/wiki/Foo_(bar)',
        href: 'https://en.wikipedia.org/wiki/Foo_(bar)',
      },
      { type: 'text', text: ')，金额' },
      { type: 'number', text: '128.50' },
      { type: 'text', text: '元，日期' },
      { type: 'number', text: '2026' },
      { type: 'text', text: '.' },
      { type: 'number', text: '12' },
      { type: 'text', text: '.' },
      { type: 'number', text: '14' },
    ],
  );

  assert.deepEqual(
    tokenizeSmsContent('快递单号 SF1234567890 查看 t.cn/A6xYz1 联系 test@example.com'),
    [
      { type: 'text', text: '快递单号 SF' },
      { type: 'number', text: '1234567890' },
      { type: 'text', text: ' 查看 ' },
      { type: 'url', text: 't.cn/A6xYz1', href: 'https://t.cn/A6xYz1' },
      { type: 'text', text: ' 联系 test@example.com' },
    ],
  );
});

test('tokenizeSmsContent does not split numbers inside URLs or false-positive prose dots', () => {
  assert.deepEqual(
    tokenizeSmsContent('http://192.168.1.1:8080/order/998877 end.to 1.info'),
    [
      { type: 'url', text: 'http://192.168.1.1:8080/order/998877', href: 'http://192.168.1.1:8080/order/998877' },
      { type: 'text', text: ' end.to ' },
      { type: 'number', text: '1' },
      { type: 'text', text: '.info' },
    ],
  );
});

test('parseHighlightTerms handles quotes and exclusions', () => {
  assert.deepEqual(parseHighlightTerms('验证码 "测试 银行" -广告'), ['验证码', '测试 银行']);
  assert.deepEqual(parseHighlightTerms('   '), []);
});

test('countSmsSegments calculates GSM and UCS2 segments', () => {
  assert.deepEqual(countSmsSegments('Hello'), { chars: 5, segments: 1, encoding: 'GSM' });
  assert.deepEqual(countSmsSegments('a'.repeat(161)), { chars: 161, segments: 2, encoding: 'GSM' });
  assert.deepEqual(countSmsSegments('你好'), { chars: 2, segments: 1, encoding: 'UCS2' });
  assert.deepEqual(countSmsSegments('你'.repeat(71)), { chars: 71, segments: 2, encoding: 'UCS2' });
});
