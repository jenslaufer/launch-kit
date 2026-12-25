// pathSegment encodes an id as exactly one URL path segment. Ids can come from
// imported data or a crafted route, and encodeURIComponent leaves "." alone:
// "." and ".." would still climb out of the segment, so they are refused.
export function pathSegment(id) {
  const s = String(id)
  if (s === '' || s === '.' || s === '..') throw new Error(`invalid id in request path: ${JSON.stringify(s)}`)
  return encodeURIComponent(s)
}
