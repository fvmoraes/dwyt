import { useState, type ButtonHTMLAttributes, type ReactNode, type MouseEvent } from 'react'

type Variant = 'primary' | 'secondary' | 'success' | 'danger' | 'ghost' | 'icon'

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant
  label?: string
  icon?: string
  size?: 'xs' | 'sm' | 'md'
  loading?: boolean
  disabled?: boolean
  title?: string
  children?: ReactNode
}

const variantClass: Record<Variant, string> = {
  primary: 'btn-primary',
  secondary: '',
  success: 'btn-success',
  danger: 'btn-danger',
  ghost: 'btn-ghost',
  icon: 'btn-ghost icon-btn',
}

const sizeClass = { xs: ' btn-xs', sm: '', md: '' }

export default function Button({
  variant = 'secondary',
  label,
  icon,
  size = 'sm',
  loading,
  disabled,
  title,
  children,
  style,
  onClick,
  ...props
}: ButtonProps) {
  // Auto-lock: when the click handler returns a Promise (an async action /
  // network request), disable the button and show a loading state until it
  // settles. This prevents duplicate submissions from multiple clicks and
  // re-enables only after the operation completes or errors.
  const [busy, setBusy] = useState(false)
  const isLoading = !!loading || busy
  const isDisabled = !!disabled || isLoading

  const handleClick = (e: MouseEvent<HTMLButtonElement>) => {
    if (isDisabled || !onClick) return
    const result = onClick(e) as unknown
    if (result && typeof (result as Promise<unknown>).then === 'function') {
      setBusy(true)
      Promise.resolve(result).finally(() => setBusy(false))
    }
  }

  return (
    <button
      {...props}
      onClick={handleClick}
      disabled={isDisabled}
      title={title || label}
      aria-label={label || title}
      aria-busy={isLoading}
      className={variantClass[variant] + sizeClass[size]}
      style={style}
    >
      {isLoading ? '···' : icon ? <span aria-hidden="true">{icon}</span> : null}
      {label ? <span>{label}</span> : null}
      {children}
    </button>
  )
}
