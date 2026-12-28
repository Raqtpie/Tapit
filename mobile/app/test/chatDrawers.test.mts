import assert from 'node:assert/strict'
import { test } from 'node:test'
import { dragAxis, drawerWidth, type DrawerSide } from '../src/ui/chatInteraction.ts'
import { drawerGesture } from '../src/ui/drawerGesture.ts'

function fixture() {
  const options = { width: 360, blocked: false }
  const mounts: (DrawerSide | undefined)[] = []
  const selections: DrawerSide[] = []
  const samples: number[] = []
  const snaps: { to: number; duration: number; done: () => void }[] = []
  const reads: ((position: number) => void)[] = []
  const gesture = drawerGesture({
    select: side => selections.push(side),
    paint: next => samples.push(next),
    animate: (to, duration, done) => snaps.push({ to, duration, done }),
    stop: read => { if (read) reads.push(read) },
  }, () => options)
  gesture.subscribe(() => mounts.push(gesture.snapshot()))
  function touch(dx = 0, dy = 0, count = 1) {
    return { pageX: 180 + dx, pageY: 400 + dy, touches: { length: count } }
  }
  function pull(dx: number) {
    gesture.begin(touch())
    assert.ok(gesture.capture(touch(dx)))
    gesture.grant()
  }
  return { gesture, touch, pull, mounts, selections, samples, snaps, reads, options }
}

test('a pull only publishes the chosen side, native samples stop at the edge and reverse closes that side', () => {
  for (const side of ['left', 'right'] as const) {
    const dir = side === 'left' ? 1 : -1
    const width = drawerWidth(360, side)
    const { gesture, touch, pull, mounts, selections, samples, snaps } = fixture()
    pull(dir * 10)
    for (let distance = 10; distance <= 500; distance++) gesture.move(touch(distance * dir))
    assert.deepEqual(mounts, [side])
    assert.equal(samples.length, width - 9)
    assert.equal(samples[0], 10 / width)
    assert.equal(samples.at(-1), 1)
    gesture.release(touch(dir * 500).pageX)
    assert.equal(snaps.length, 0)
    pull(-dir * 40)
    gesture.move(touch(-dir * 650))
    gesture.release(touch(-dir * 650).pageX)
    assert.deepEqual(selections, [side])
    assert.deepEqual(mounts, [side, undefined])
    assert.equal(samples.at(-1), 0)
    assert.equal(snaps.length, 0)
  }
})

test('use the release coordinate, retain the original 62/54 dp limits and shorten near-end snaps', () => {
  for (const sign of [1, -1]) {
    const { gesture, touch, pull, snaps, mounts } = fixture()
    const side = sign === 1 ? 'left' : 'right'
    for (const [distance, to] of [[62, 0], [63, 1], [-54, 1], [-55, 0]]) {
      pull(12 * Math.sign(distance) * sign)
      gesture.release(touch(sign * distance).pageX)
      assert.equal(snaps.at(-1)?.to, to)
      snaps.at(-1)!.done()
    }
    assert.deepEqual(mounts, [side, undefined, side, undefined])
    assert.ok(snaps[0].duration < snaps[3].duration && snaps[3].duration < 165)
    assert.ok(snaps[2].duration < snaps[1].duration && snaps[1].duration < 215)
  }
})

test('vertical intent, excluded controls, a blocking sheet or extra fingers cannot turn into drawer drags', () => {
  assert.equal(dragAxis(9, 8), 'waiting')
  assert.equal(dragAxis(11, 10), 'vertical')
  assert.equal(dragAxis(-12, 5), 'horizontal')
  const { gesture, options, touch, mounts } = fixture()
  for (const interrupt of [
    () => assert.equal(gesture.capture(touch(10, 11)), false),
    () => assert.equal(gesture.capture(touch(-50, 80)), false),
    () => assert.equal(gesture.capture(touch(12, 1, 2)), false),
    () => gesture.exclude(),
    () => { options.blocked = true; assert.equal(gesture.capture(touch(15)), false) },
    () => gesture.begin(touch(0, 0, 2)),
    () => gesture.cancel(),
  ]) {
    gesture.begin(touch())
    interrupt()
    options.blocked = false
    assert.equal(gesture.capture(touch(180)), false)
  }
  assert.deepEqual(mounts, [])
})

test('multitouch, a sheet and termination restore the previous panel and cancel pending holds', ctx => {
  ctx.mock.timers.enable({ apis: ['setTimeout'] })
  const { gesture, options, pull, touch, snaps, mounts } = fixture()
  gesture.begin(touch())
  gesture.hold.start(180, 400, () => assert.fail('a swipe must not open the editor'))
  assert.ok(gesture.capture(touch(100)))
  gesture.grant()
  ctx.mock.timers.tick(800)
  gesture.begin(touch(100, 0, 2))
  gesture.release(touch(110).pageX)
  assert.equal(snaps[0].to, 0)
  snaps[0].done()
  gesture.open('right')
  snaps[1].done()
  pull(95)
  gesture.cancel()
  assert.equal(snaps[2].to, 1)
  snaps[2].done()
  pull(90)
  options.blocked = true
  gesture.move(touch(120))
  assert.equal(snaps[3].to, 1)
  snaps[3].done()
  assert.deepEqual(mounts, ['left', undefined, 'right'])
})

test('a new drag interrupts the native snap at its actual position without switching panels', () => {
  const { gesture, pull, touch, reads, snaps, samples, mounts } = fixture()
  gesture.open('left')
  assert.equal(snaps[0].duration, 215)
  pull(-20)
  gesture.move(touch(-76))
  assert.equal(samples.length, 0)
  reads[0](0.75)
  assert.equal(samples.at(-1), 0.5)
  gesture.release(touch(-76).pageX)
  assert.equal(snaps[1].to, 0)
  pull(76)
  reads[1](0.25)
  assert.equal(samples.at(-1), 0.5)
  gesture.release(touch(76).pageX)
  assert.equal(snaps[2].to, 1)
  snaps[2].done()
  snaps[1].done()
  snaps[0].done()
  assert.deepEqual(mounts, ['left'])
  gesture.dismiss()
  assert.equal(snaps[3].duration, 165)
  snaps[3].done()
  assert.deepEqual(mounts, ['left', undefined])
})

test('late native position and completion callbacks cannot affect a later gesture or a disposed chat', () => {
  const { gesture, pull, touch, reads, snaps, samples, mounts } = fixture()
  gesture.open('right')
  pull(72)
  gesture.release(touch(72).pageX)
  assert.equal(snaps[1].to, 0)
  snaps[1].done()
  pull(80)
  const before = samples.slice()
  reads[0](0.9)
  snaps[0].done()
  assert.deepEqual(samples, before)
  gesture.dismiss()
  gesture.dispose()
  snaps[2].done()
  assert.deepEqual(mounts, ['right', undefined, 'left'])
})

test('finishing a close before crossing the threshold cannot make the same touch open the opposite side', () => {
  const { gesture, touch, snaps, mounts } = fixture()
  gesture.open('left')
  snaps[0].done()
  gesture.dismiss()
  gesture.begin(touch())
  assert.equal(gesture.capture(touch(-8)), false)
  snaps[1].done()
  assert.equal(gesture.capture(touch(-110)), false)
  assert.deepEqual(mounts, ['left', undefined])
})
