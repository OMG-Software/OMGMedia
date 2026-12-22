import 'react';

declare module 'react' {
  interface CSSProperties {
    '--filled'?: string; // how much of a slider is coloured in
  }
}
