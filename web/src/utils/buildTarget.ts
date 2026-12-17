export const DEFAULT_RUNTIME_IMAGE = 'alpine:3.22'
export const runtimeImageOptions = [
  DEFAULT_RUNTIME_IMAGE, 'node:24-alpine', 'golang:1.26-alpine', 'python:3.14-alpine', 'maven:3.9-eclipse-temurin-21-alpine',
].map(value => ({ value }))

// 留空沿用方案或默认值。前端提示常见输入错误，完整引用由服务端 distribution/reference 校验。
export function buildRuntimeImageError(value?: string): string {
  const image = value?.trim()
  if (!image) return ''
  if (image.length > 512) return '运行镜像最多 512 个字符'
  const [name, digest, ...extra] = image.split('@')
  const last = name.split('/').at(-1) || ''
  const [repository, tag, ...rest] = last.split(':')
  if (/[\s?#\\]/.test(image) || name.startsWith('/') || name.includes('//') || extra.length || rest.length ||
      !/^[a-z0-9][a-z0-9._-]*$/.test(repository) ||
      (tag !== undefined && !/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/.test(tag)) ||
      (digest !== undefined && !/^(sha256:[a-f0-9]{64}|sha384:[a-f0-9]{96}|sha512:[a-f0-9]{128})$/.test(digest))) {
    return '请填写有效的运行镜像，例如 node:24-alpine'
  }
  return (!tag && !digest) || tag?.toLowerCase() === 'latest' ? '请指定固定版本的 Tag 或摘要，不能使用 latest' : ''
}

export const dockerBuildPlatformOptions = [
  { value: 'linux/amd64', label: 'AMD64（linux/amd64）' },
  { value: 'linux/arm64', label: 'ARM64（linux/arm64）' },
]

export function dockerBuildPlatformError(value?: string): string {
  return !value || dockerBuildPlatformOptions.some(option => option.value === value.trim())
    ? ''
    : '构建平台只能选择 linux/amd64 或 linux/arm64'
}

export function dockerTargetError(value?: string): string {
  const target = (value || '').trim()
  return !target || /^[A-Za-z0-9_.-]{1,128}$/.test(target)
    ? ''
    : 'Docker target 只能填写一个阶段名，最多 128 个字符，只能包含字母、数字、下划线、点或连字符'
}
