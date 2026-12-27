/** The Layers mark, with the gold tile of the artwork in the header at its top. `layers.svg` is the same mark as a favicon. */
export function Mark() {
  return (
    <svg className="mark" viewBox="0 0 32 32" width="32" height="32" fill="currentColor" shapeRendering="crispEdges" aria-hidden="true">
      <path fillRule="evenodd" d="M14 0H18V2H22V4H26V6H30V8H32V10H30V12H26V14H22V16H18V18H14V16H10V14H6V12H2V10H0V8H2V6H6V4H10V2H14ZM16 6H14V8H10V10H14V12H18V10H22V8H18V6Z" />
      <path fill="var(--amber)" d="M14 6H18V8H22V10H18V12H14V10H10V8H14Z" />
      <path opacity=".75" d="M0 14H4V16H8V18H12V20H20V18H24V16H28V14H32V18H30V20H26V22H22V24H18V26H14V24H10V22H6V20H2V18H0Z" />
      <path opacity=".5" d="M0 22H4V24H8V26H12V28H20V26H24V24H28V22H32V26H28V28H24V30H20V32H12V30H8V28H4V26H0Z" />
    </svg>
  );
}

/** The mark drawn large in lines, for a screen that has nothing else to show. */
export function Layers() {
  return (
    <svg className="layers" viewBox="0 0 126 92" width="150" height="110" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" aria-hidden="true">
      <path d="M63 5l54 27-54 27L9 32z" />
      <path d="M53 32l10-5 10 5-10 5z" fill="var(--amber)" stroke="none" />
      <path d="M9 46l54 27 54-27" opacity=".7" />
      <path d="M9 60l54 27 54-27" opacity=".4" />
    </svg>
  );
}
