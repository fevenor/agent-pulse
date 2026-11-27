// 连续阅读只按实际绘制确认计时；缺少一次重绘不等于离开视口。
use std::{
    collections::{BTreeMap, BTreeSet},
    time::{Duration, Instant},
};

#[derive(Default)]
pub struct ReadTracker {
    pub requested: BTreeSet<String>,
    since: BTreeMap<String, Instant>,
    last_sample: Option<Instant>,
}
impl ReadTracker {
    pub fn reset_timing(&mut self) {
        self.since.clear();
        self.last_sample = None;
    }
    pub fn clear(&mut self) {
        self.reset_timing();
        self.requested.clear();
    }
    pub fn forget(&mut self, id: &str) {
        self.since.remove(id);
    }
    pub fn observe(
        &mut self,
        now: Instant,
        visible: &BTreeSet<String>,
        unread: &BTreeSet<String>,
        delay: Duration,
    ) -> Vec<String> {
        // 长暂停后的旧画面不能证明期间持续可读；恢复后重新计时。
        if self
            .last_sample
            .is_some_and(|last| now.saturating_duration_since(last) > Duration::from_millis(500))
        {
            self.reset_timing();
        }
        self.last_sample = Some(now);
        self.since
            .retain(|id, _| visible.contains(id) && unread.contains(id));
        self.requested.retain(|id| unread.contains(id));
        let mut ready = Vec::new();
        for id in visible {
            if !unread.contains(id) || self.requested.contains(id) {
                continue;
            }
            let start = self.since.entry(id.clone()).or_insert(now);
            if now.saturating_duration_since(*start) >= delay {
                self.requested.insert(id.clone());
                ready.push(id.clone());
            }
        }
        ready
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn actual_elapsed_time_and_skipped_frames_do_not_reset_reading() {
        let start = Instant::now();
        let ids = BTreeSet::from(["event".into()]);
        let mut tracker = ReadTracker::default();
        for ms in [0, 100, 250, 400, 700, 1000, 1300, 1499] {
            assert!(
                tracker
                    .observe(
                        start + Duration::from_millis(ms),
                        &ids,
                        &ids,
                        Duration::from_millis(1500)
                    )
                    .is_empty()
            );
        }
        assert_eq!(
            tracker.observe(
                start + Duration::from_millis(1500),
                &ids,
                &ids,
                Duration::from_millis(1500)
            ),
            vec!["event"]
        );
        assert!(
            tracker
                .observe(
                    start + Duration::from_millis(1600),
                    &ids,
                    &ids,
                    Duration::from_millis(1500)
                )
                .is_empty()
        );
    }
    #[test]
    fn invisible_pause_and_setting_change_restart_continuous_reading() {
        let start = Instant::now();
        let ids = BTreeSet::from(["event".into()]);
        let mut tracker = ReadTracker::default();
        let delay = Duration::from_millis(300);
        assert!(tracker.observe(start, &ids, &ids, delay).is_empty());
        assert!(
            tracker
                .observe(
                    start + Duration::from_millis(200),
                    &BTreeSet::new(),
                    &ids,
                    delay
                )
                .is_empty()
        );
        assert!(
            tracker
                .observe(start + Duration::from_millis(300), &ids, &ids, delay)
                .is_empty()
        );
        assert!(
            tracker
                .observe(start + Duration::from_secs(5), &ids, &ids, delay)
                .is_empty()
        );
        tracker.reset_timing();
        assert!(
            tracker
                .observe(
                    start + Duration::from_millis(5100),
                    &ids,
                    &ids,
                    Duration::from_millis(100)
                )
                .is_empty()
        );
        assert_eq!(
            tracker.observe(
                start + Duration::from_millis(5200),
                &ids,
                &ids,
                Duration::from_millis(100)
            ),
            vec!["event"]
        );
    }
}
