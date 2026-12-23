import { useEffect, useRef, useState } from "react";
import { LeftOutlined, PauseOutlined, CaretRightFilled, RightOutlined } from "@ant-design/icons";

const makes = ["Honda", "Hyundai", "Toyota", "Subaru", "Volkswagen", "Mercedes-Benz", "Mazda", "Volvo"];

export function Brands() {
  return (
    <footer className="makes" aria-label="Our brands">
      {makes.map(make => (
        <img key={make} src={`/brands/${make.toLowerCase()}.svg`} alt={make} title={make} />
      ))}
    </footer>
  );
}

const stores = [
  { name: "Great Lakes Subaru", city: "Findlay, OH", photo: "/findlay.jpg", focus: "71%" },
  { name: "Great Lakes Honda", city: "Akron, OH", photo: "/dealerships/akron.webp", focus: "49%" },
  { name: "Great Lakes Hyundai of Dublin", city: "Columbus, OH", photo: "/dealerships/dublin.webp", focus: "2%" },
  { name: "Mercedes-Benz of Canton", city: "Canton, OH", photo: "/dealerships/mercedes-benz.webp", focus: "68%" },
  { name: "Great Lakes Honda City", city: "Liverpool, NY", photo: "/dealerships/liverpool.webp", focus: "0%" },
  { name: "Great Lakes Toyota", city: "Findlay, OH", photo: "/dealerships/toyota.webp", focus: "55%" },
  { name: "Great Lakes Honda of Fishers", city: "Fishers, IN", photo: "/dealerships/fishers.webp", focus: "43%" },
  { name: "Volvo Cars Canton", city: "Canton, OH", photo: "/dealerships/volvo.webp", focus: "80%" },
  { name: "Great Lakes Hyundai", city: "Streetsboro, OH", photo: "/dealerships/streetsboro.webp", focus: "68%" },
  { name: "Great Lakes Honda West", city: "Elyria, OH", photo: "/dealerships/elyria.webp", focus: "44%" },
  { name: "Volkswagen & Mazda of Canton", city: "Canton, OH", photo: "/dealerships/volkswagen-mazda.webp", focus: "58%" },
  { name: "Honda of Short Pump", city: "Richmond, VA", photo: "/dealerships/short-pump.webp", focus: "10%" },
];

const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");

export function Dealerships() {
  const panel = useRef<HTMLElement>(null);
  const [paused, setPaused] = useState(reducedMotion.matches);
  const [slides, setSlides] = useState([0]);
  const [current] = slides;
  const store = stores[current];

  function move(step: number) {
    setSlides(([from]) => [(from + step + stores.length) % stores.length, from]);
  }

  useEffect(() => {
    const update = () => setPaused(reducedMotion.matches);
    reducedMotion.addEventListener("change", update);
    return () => reducedMotion.removeEventListener("change", update);
  }, []);

  useEffect(() => {
    if (paused) return;
    const timer = window.setInterval(() => {
      if (!document.hidden && panel.current?.offsetWidth) move(1);
    }, 6500);
    return () => window.clearInterval(timer);
  }, [paused, current]);

  return (
    <aside className="dealership" ref={panel} aria-label="Our dealerships" aria-roledescription="carousel">
      {slides.map(index => {
        const { photo, focus } = stores[index];
        return <img key={photo} src={photo} alt="" loading="lazy"
          className={index === current ? "current" : ""}
          style={{ objectPosition: focus }}
          onLoad={event => { event.currentTarget.dataset.ready = "true"; }}
        />;
      })}
      <p>Great Cars.<br />Great People.<br />Great Lakes.</p>
      <div className="slide-footer">
        <div aria-live={paused ? "polite" : "off"}>
          <strong>{store.name}</strong>
          <span>{store.city}</span>
        </div>
        <div className="slide-controls">
          <button aria-label="Previous dealership" onClick={() => move(-1)}><LeftOutlined /></button>
          <button aria-label={paused ? "Play slideshow" : "Pause slideshow"} onClick={() => setPaused(!paused)}>
            {paused ? <CaretRightFilled /> : <PauseOutlined />}
          </button>
          <button aria-label="Next dealership" onClick={() => move(1)}><RightOutlined /></button>
        </div>
      </div>
    </aside>
  );
}
